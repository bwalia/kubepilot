package k8s

import (
	"context"
	"sort"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// maxLaterRuns caps how many newer runs of a CronJob are reported.
const maxLaterRuns = 5

// JobRun is one run of a Job.
type JobRun struct {
	Name       string     `json:"name"`
	Status     string     `json:"status"` // Complete, Failed, Active, Pending
	StartedAt  *time.Time `json:"started_at,omitempty"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

// JobContext places a Job's pod in the history of its Job and CronJob, so a
// failure from an old run is not mistaken for one that is still happening.
type JobContext struct {
	Job          string `json:"job"`
	JobStatus    string `json:"job_status"`
	CronJob      string `json:"cron_job,omitempty"`
	Schedule     string `json:"schedule,omitempty"`
	BackoffLimit *int32 `json:"backoff_limit,omitempty"`
	// LaterRuns are runs of the same CronJob created after this pod's Job,
	// newest first.
	LaterRuns []JobRun `json:"later_runs,omitempty"`
}

// LatestLaterRun returns the newest finished later run, if any.
func (j *JobContext) LatestLaterRun() *JobRun {
	if j == nil {
		return nil
	}
	for i := range j.LaterRuns {
		if s := j.LaterRuns[i].Status; s == "Complete" || s == "Failed" {
			return &j.LaterRuns[i]
		}
	}
	return nil
}

// jobContext returns the Job history for a pod owned by a Job, or nil when the
// pod has no Job owner or the Job cannot be read.
func (c *Client) jobContext(ctx context.Context, pod *corev1.Pod) *JobContext {
	jobName := ""
	for _, ref := range pod.OwnerReferences {
		if ref.Kind == "Job" {
			jobName = ref.Name
			break
		}
	}
	if jobName == "" {
		return nil
	}
	jobs := c.Core.BatchV1().Jobs(pod.Namespace)
	job, err := jobs.Get(ctx, jobName, metav1.GetOptions{})
	if err != nil {
		return nil
	}
	jc := &JobContext{Job: job.Name, JobStatus: jobStatus(*job), BackoffLimit: job.Spec.BackoffLimit}

	var cron *metav1.OwnerReference
	for i, ref := range job.OwnerReferences {
		if ref.Kind == "CronJob" {
			cron = &job.OwnerReferences[i]
			break
		}
	}
	if cron == nil {
		return jc
	}
	jc.CronJob = cron.Name
	if cj, err := c.Core.BatchV1().CronJobs(pod.Namespace).Get(ctx, cron.Name, metav1.GetOptions{}); err == nil {
		jc.Schedule = cj.Spec.Schedule
	}

	list, err := jobs.List(ctx, metav1.ListOptions{})
	if err != nil {
		return jc
	}
	var later []batchv1.Job
	for _, j := range list.Items {
		if j.Name == job.Name || !j.CreationTimestamp.After(job.CreationTimestamp.Time) {
			continue
		}
		for _, ref := range j.OwnerReferences {
			if ref.UID == cron.UID {
				later = append(later, j)
				break
			}
		}
	}
	sort.Slice(later, func(a, b int) bool {
		return later[a].CreationTimestamp.After(later[b].CreationTimestamp.Time)
	})
	if len(later) > maxLaterRuns {
		later = later[:maxLaterRuns]
	}
	for i := range later {
		j := &later[i]
		run := JobRun{Name: j.Name, Status: jobStatus(*j)}
		if j.Status.StartTime != nil {
			run.StartedAt = timePtr(*j.Status.StartTime)
		}
		if j.Status.CompletionTime != nil {
			run.FinishedAt = timePtr(*j.Status.CompletionTime)
		} else {
			for _, cond := range j.Status.Conditions {
				if cond.Type == batchv1.JobFailed && cond.Status == corev1.ConditionTrue {
					run.FinishedAt = timePtr(cond.LastTransitionTime)
				}
			}
		}
		jc.LaterRuns = append(jc.LaterRuns, run)
	}
	return jc
}
