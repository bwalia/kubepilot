package ai

import (
	"strings"
	"testing"
	"time"

	"github.com/kubepilot/kubepilot/pkg/k8s"
)

// pastJobFailure mirrors spectoncr-image-updater-29937700 in acc: the image
// pulled, the script's curl hit a DNS blip, and later runs completed.
func pastJobFailure() *k8s.PodDiagnostics {
	started := time.Date(2026, 12, 3, 1, 40, 15, 0, time.UTC)
	finished := started.Add(8 * time.Second)
	later := time.Date(2026, 12, 19, 23, 50, 3, 0, time.UTC)
	return &k8s.PodDiagnostics{
		Name: "updater-1-abc", Namespace: "acc", Phase: "Failed",
		OwnerChain: []k8s.OwnerRef{{Kind: "Job", Name: "updater-1"}},
		ContainerStatuses: []k8s.ContainerDiag{{
			Name: "updater", Image: "alpine/k8s:1.30.2", ImageID: "docker.io/alpine/k8s@sha256:cd56",
			State: "Terminated", StateReason: "Error", ExitCode: 1, StartedAt: &started, FinishedAt: &finished,
		}},
		Job: &k8s.JobContext{
			Job: "updater-1", JobStatus: "Failed", CronJob: "updater", Schedule: "*/5 * * * *",
			LaterRuns: []k8s.JobRun{{Name: "updater-9", Status: "Complete", FinishedAt: &later}},
		},
	}
}

func TestIdentifyScenario_PastJobFailure(t *testing.T) {
	if got := identifyScenario(pastJobFailure()); got != "PastJobFailure" {
		t.Fatalf("identifyScenario=%q want PastJobFailure", got)
	}
	// The most recent run failing is still a live failure.
	d := pastJobFailure()
	d.Job.LaterRuns[0].Status = "Failed"
	if got := identifyScenario(d); got != "Error" {
		t.Fatalf("identifyScenario=%q want Error when the later run also failed", got)
	}
	d = pastJobFailure()
	d.Job.LaterRuns = nil
	if got := identifyScenario(d); got != "Error" {
		t.Fatalf("identifyScenario=%q want Error with no later runs", got)
	}
}

func TestFormatContainerStatuses_ShowsPullAndTimes(t *testing.T) {
	out := formatContainerStatuses(pastJobFailure().ContainerStatuses)
	for _, want := range []string{"image_pulled=yes", "started=2026-12-03T01:40:15Z", "finished=2026-12-03T01:40:23Z"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}
	if out := formatContainerStatuses([]k8s.ContainerDiag{{Name: "app", State: "Waiting", StateReason: "ImagePullBackOff"}}); !strings.Contains(out, "image_pulled=no") {
		t.Fatalf("waiting container should say image_pulled=no:\n%s", out)
	}
}

func TestFormatJobHistory(t *testing.T) {
	now := time.Date(2026, 12, 19, 23, 55, 0, 0, time.UTC)
	out := formatJobHistory(pastJobFailure().Job, now)
	for _, want := range []string{"Job: updater-1 (status=Failed", "CronJob: updater", "updater-9: Complete", "(4m ago)", "not ongoing"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}
	if out := formatJobHistory(nil, now); out != "(not owned by a Job)" {
		t.Fatalf("nil job: %q", out)
	}
}

func TestApplyStatusGuards_PastJobFailure(t *testing.T) {
	// What KubePilot actually produced for the pod.
	report := &RCAReport{
		Severity:   SeverityHigh,
		RootCause:  RootCause{Category: "ImagePull", Summary: "Failed to pull Docker image due to DNS resolution issues"},
		Confidence: 0.8,
		Remediation: []RemediationStep{{
			Order: 1, Action: "delete_pod",
			Command: "kubectl delete pod spectoncr-image-updater-29937700 -n acc; kubectl run spectoncr-image-updater-29937700 -n acc --image=docker.io/alpine/k8s:1.30.2",
		}},
	}
	applyStatusGuards(report, pastJobFailure(), "acc")

	if report.Severity != SeverityLow {
		t.Errorf("severity=%s want low", report.Severity)
	}
	if report.Confidence > 0.4 {
		t.Errorf("confidence=%.2f, want capped at 0.4 for an ImagePull diagnosis of a pulled image", report.Confidence)
	}
	if len(report.Remediation) != 1 || report.Remediation[0].Command != "kubectl delete job updater-1 -n acc" || report.Remediation[0].Order != 1 {
		t.Fatalf("remediation should be only the Job cleanup: %+v", report.Remediation)
	}
	if len(report.EvidenceChain) < 2 ||
		!strings.Contains(report.EvidenceChain[0].Data, "Image was pulled") ||
		!strings.Contains(report.EvidenceChain[1].Data, "updater-9, completed at 2026-12-19T23:50:03Z") {
		t.Fatalf("evidence: %+v", report.EvidenceChain)
	}
}

func TestApplyStatusGuards_LeavesOtherPodsAlone(t *testing.T) {
	diag := &k8s.PodDiagnostics{
		OwnerChain:        []k8s.OwnerRef{{Kind: "ReplicaSet", Name: "web-abc"}},
		ContainerStatuses: []k8s.ContainerDiag{{Name: "web", State: "Waiting", StateReason: "ImagePullBackOff"}},
	}
	report := &RCAReport{
		Severity: SeverityHigh, RootCause: RootCause{Category: "ImagePull"}, Confidence: 0.9,
		Remediation: []RemediationStep{{Order: 1, Action: "delete_pod", Command: "kubectl delete pod web-abc-1 -n acc"}},
	}
	applyStatusGuards(report, diag, "acc")
	if report.Severity != SeverityHigh || report.Confidence != 0.9 || len(report.Remediation) != 1 || len(report.EvidenceChain) != 0 {
		t.Fatalf("a real image-pull failure on a Deployment pod must be left as is: %+v", report)
	}
}
