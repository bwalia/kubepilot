package k8s

import (
	"context"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
)

func TestPodDiagnosticsJobHistory(t *testing.T) {
	base := time.Date(2026, 12, 3, 1, 40, 0, 0, time.UTC)
	cronRef := metav1.OwnerReference{Kind: "CronJob", Name: "updater", UID: types.UID("cron-uid")}
	otherCron := metav1.OwnerReference{Kind: "CronJob", Name: "other", UID: types.UID("other-uid")}
	job := func(name string, at time.Time, owner metav1.OwnerReference, cond batchv1.JobConditionType) *batchv1.Job {
		done := metav1.NewTime(at.Add(5 * time.Second))
		j := &batchv1.Job{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "acc", CreationTimestamp: metav1.NewTime(at),
				OwnerReferences: []metav1.OwnerReference{owner}},
			Status: batchv1.JobStatus{Conditions: []batchv1.JobCondition{{Type: cond, Status: corev1.ConditionTrue, LastTransitionTime: done}}},
		}
		if cond == batchv1.JobComplete {
			j.Status.CompletionTime = &done
		}
		return j
	}
	started := metav1.NewTime(base.Add(15 * time.Second))
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "updater-1-abc", Namespace: "acc",
			OwnerReferences: []metav1.OwnerReference{{Kind: "Job", Name: "updater-1"}}},
		Status: corev1.PodStatus{Phase: corev1.PodFailed, ContainerStatuses: []corev1.ContainerStatus{{
			Name: "updater", Image: "alpine/k8s:1.30.2", ImageID: "docker.io/alpine/k8s@sha256:cd56",
			State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
				ExitCode: 1, Reason: "Error", StartedAt: started, FinishedAt: metav1.NewTime(base.Add(23 * time.Second))}},
		}}},
	}
	client := &Client{Core: fake.NewSimpleClientset(pod,
		&batchv1.CronJob{ObjectMeta: metav1.ObjectMeta{Name: "updater", Namespace: "acc", UID: "cron-uid"}, Spec: batchv1.CronJobSpec{Schedule: "*/5 * * * *"}},
		job("updater-0", base.Add(-time.Hour), cronRef, batchv1.JobComplete), // older: ignored
		job("updater-1", base, cronRef, batchv1.JobFailed),
		job("updater-2", base.Add(5*time.Minute), cronRef, batchv1.JobFailed),
		job("updater-3", base.Add(10*time.Minute), cronRef, batchv1.JobComplete),
		job("unrelated", base.Add(20*time.Minute), otherCron, batchv1.JobFailed), // another CronJob: ignored
	)}

	diag, err := client.GetPodDiagnostics(context.Background(), "acc", "updater-1-abc")
	if err != nil {
		t.Fatal(err)
	}
	cs := diag.ContainerStatuses[0]
	if cs.ImageID == "" || cs.StartedAt == nil || !cs.StartedAt.Equal(started.Time) || cs.FinishedAt == nil {
		t.Fatalf("container status missing image ID or times: %+v", cs)
	}
	jc := diag.Job
	if jc == nil || jc.Job != "updater-1" || jc.JobStatus != "Failed" || jc.CronJob != "updater" || jc.Schedule != "*/5 * * * *" {
		t.Fatalf("job context: %+v", jc)
	}
	if len(jc.LaterRuns) != 2 || jc.LaterRuns[0].Name != "updater-3" || jc.LaterRuns[1].Name != "updater-2" {
		t.Fatalf("later runs should be updater-3, updater-2 newest first: %+v", jc.LaterRuns)
	}
	if latest := jc.LatestLaterRun(); latest == nil || latest.Status != "Complete" || latest.FinishedAt == nil {
		t.Fatalf("latest later run: %+v", latest)
	}
}

func TestPodDiagnosticsNoJob(t *testing.T) {
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "acc",
		OwnerReferences: []metav1.OwnerReference{{Kind: "ReplicaSet", Name: "web-abc"}}}}
	diag, err := (&Client{Core: fake.NewSimpleClientset(pod)}).GetPodDiagnostics(context.Background(), "acc", "web")
	if err != nil || diag.Job != nil {
		t.Fatalf("diag.Job=%+v err=%v, want nil", diag.Job, err)
	}
}
