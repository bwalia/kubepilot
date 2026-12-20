package ai

import (
	"fmt"
	"strings"
	"time"

	"github.com/kubepilot/kubepilot/pkg/k8s"
)

// The checks in this file read facts from the pod's status that the model is
// prone to misread: whether the image was pulled, and whether a Job's failure
// is still happening or a later run has already succeeded.

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// imagePulled reports whether every container pulled its image (the kubelet
// sets an image ID) and none is waiting on a pull.
func imagePulled(diag *k8s.PodDiagnostics) bool {
	if len(diag.ContainerStatuses) == 0 {
		return false
	}
	for _, cs := range diag.ContainerStatuses {
		if cs.ImageID == "" || cs.StateReason == "ErrImagePull" || cs.StateReason == "ImagePullBackOff" {
			return false
		}
	}
	return true
}

// isPastJobFailure reports a pod from a failed Job run whose containers have
// all stopped, where a later run of the same CronJob has completed.
func isPastJobFailure(diag *k8s.PodDiagnostics) bool {
	if diag.Job == nil || diag.Job.JobStatus != "Failed" {
		return false
	}
	for _, cs := range diag.ContainerStatuses {
		if cs.State != "Terminated" {
			return false
		}
	}
	latest := diag.Job.LatestLaterRun()
	return latest != nil && latest.Status == "Complete"
}

// formatJobHistory renders the Job History prompt section.
func formatJobHistory(jc *k8s.JobContext, now time.Time) string {
	if jc == nil {
		return "(not owned by a Job)"
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "Job: %s (status=%s", jc.Job, jc.JobStatus)
	if jc.BackoffLimit != nil {
		fmt.Fprintf(&sb, ", backoffLimit=%d", *jc.BackoffLimit)
	}
	sb.WriteString(")\n")
	if jc.CronJob == "" {
		return sb.String()
	}
	fmt.Fprintf(&sb, "CronJob: %s (schedule=%q)\n", jc.CronJob, jc.Schedule)
	if len(jc.LaterRuns) == 0 {
		sb.WriteString("Later runs: none — this is the most recent run, so the failure may be ongoing.\n")
		return sb.String()
	}
	sb.WriteString("Later runs of the same CronJob (newest first):\n")
	for _, run := range jc.LaterRuns {
		fmt.Fprintf(&sb, "- %s: %s", run.Name, run.Status)
		if run.FinishedAt != nil {
			fmt.Fprintf(&sb, ", finished %s (%s ago)", run.FinishedAt.UTC().Format(time.RFC3339), ago(now, *run.FinishedAt))
		}
		sb.WriteString("\n")
	}
	if latest := jc.LatestLaterRun(); latest != nil && latest.Status == "Complete" && jc.JobStatus == "Failed" {
		sb.WriteString("Verdict: a later run completed successfully, so this pod's failure is in the past and not ongoing.\n")
	}
	return sb.String()
}

func ago(now, t time.Time) string {
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "under a minute"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

// ownedByJob reports whether the pod's controller is a Job.
func ownedByJob(diag *k8s.PodDiagnostics) bool {
	for _, o := range diag.OwnerChain {
		if o.Kind == "Job" {
			return true
		}
	}
	return false
}

// applyStatusGuards corrects a report where it contradicts the pod's status:
// it drops remediation that cannot work for a Job's pod, flags an ImagePull
// diagnosis for a pod whose image was pulled, and marks a past Job failure as
// such.
func applyStatusGuards(report *RCAReport, diag *k8s.PodDiagnostics, namespace string) {
	if report == nil || diag == nil {
		return
	}
	now := time.Now().UTC()
	var lead []Evidence

	if ownedByJob(diag) {
		jobFinished := diag.Job != nil && (diag.Job.JobStatus == "Failed" || diag.Job.JobStatus == "Complete")
		kept := report.Remediation[:0]
		for _, step := range report.Remediation {
			cmd := strings.ToLower(step.Command)
			if strings.Contains(cmd, "kubectl run ") {
				continue // an unmanaged pod with none of the Job's command, env or service account
			}
			if jobFinished && (step.Action == "delete_pod" || strings.Contains(cmd, "delete pod")) {
				continue // a finished Job never recreates its pod
			}
			kept = append(kept, step)
		}
		report.Remediation = kept
		if diag.Job != nil && diag.Job.JobStatus == "Failed" && !hasJobCleanup(report.Remediation, diag.Job.Job) {
			report.Remediation = append(report.Remediation, RemediationStep{
				Action:      "manual",
				Description: "Delete the failed Job run; this also removes its pods. It does not touch the CronJob or later runs.",
				Command:     fmt.Sprintf("kubectl delete job %s -n %s", diag.Job.Job, namespace),
				Risk:        "safe",
				RequiresCR:  true,
			})
		}
		for i := range report.Remediation {
			report.Remediation[i].Order = i + 1
		}
	}

	if strings.EqualFold(report.RootCause.Category, "ImagePull") && imagePulled(diag) {
		var ids []string
		for _, cs := range diag.ContainerStatuses {
			ids = append(ids, fmt.Sprintf("%s image_id=%s", cs.Name, cs.ImageID))
		}
		lead = append(lead, Evidence{
			Source:    "status",
			Data:      "Image was pulled: " + strings.Join(ids, ", "),
			Relevance: "Contradicts the ImagePull diagnosis: the container started, so any pull or DNS error is from the application's own network calls. Treat this report as unconfirmed.",
			Timestamp: now,
		})
		if report.Confidence > 0.4 {
			report.Confidence = 0.4
		}
	}

	if isPastJobFailure(diag) {
		latest := diag.Job.LatestLaterRun()
		data := fmt.Sprintf("Job %s failed; a later run of CronJob %s, %s, completed", diag.Job.Job, diag.Job.CronJob, latest.Name)
		if latest.FinishedAt != nil {
			data += " at " + latest.FinishedAt.UTC().Format(time.RFC3339)
		}
		lead = append(lead, Evidence{
			Source:    "status",
			Data:      data,
			Relevance: "The failure is in the past and is not ongoing.",
			Timestamp: now,
		})
		if report.Severity == SeverityCritical || report.Severity == SeverityHigh || report.Severity == SeverityMedium {
			report.Severity = SeverityLow
		}
	}

	if len(lead) > 0 {
		report.EvidenceChain = append(lead, report.EvidenceChain...)
	}
}

func hasJobCleanup(steps []RemediationStep, job string) bool {
	for _, s := range steps {
		if strings.Contains(s.Command, "delete job") && strings.Contains(s.Command, job) {
			return true
		}
	}
	return false
}
