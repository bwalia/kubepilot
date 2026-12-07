package k8s

import (
	"reflect"
	"testing"

	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func residencyNode(name string, labels map[string]string) corev1.Node {
	n := corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: labels}}
	n.Status.Conditions = []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}
	return n
}

func residencyPod(ns, name, node, rs, hash string) corev1.Pod {
	ctrl := true
	p := corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, Labels: map[string]string{}}}
	if rs != "" {
		p.OwnerReferences = []metav1.OwnerReference{{Kind: "ReplicaSet", Name: rs, Controller: &ctrl}}
		p.Labels["pod-template-hash"] = hash
	}
	p.Spec.NodeName = node
	p.Status.Phase = corev1.PodRunning
	return p
}

func TestNodeLocationCountrySources(t *testing.T) {
	cases := []struct {
		labels      map[string]string
		wantCountry string
		wantSource  string
		wantRegion  string
	}{
		{map[string]string{LabelCountry: "gb", corev1.LabelTopologyRegion: "eu-west-1"}, "GB", SourceLabel, "eu-west-1"},
		{map[string]string{LabelCountry: "uk"}, "GB", SourceLabel, ""},
		{map[string]string{corev1.LabelTopologyRegion: "eu-west-1"}, "IE", SourceInferred, "eu-west-1"},
		{map[string]string{corev1.LabelFailureDomainBetaRegion: "europe-west2"}, "GB", SourceInferred, "europe-west2"},
		{map[string]string{LabelRegion: "london-dc1"}, "", SourceUnknown, "london-dc1"},
		{nil, "", SourceUnknown, ""},
	}
	for _, c := range cases {
		got := nodeLocation(residencyNode("n", c.labels))
		if got.Country != c.wantCountry || got.CountrySource != c.wantSource || got.Region != c.wantRegion {
			t.Errorf("labels %v: got country=%q source=%q region=%q, want %q %q %q",
				c.labels, got.Country, got.CountrySource, got.Region, c.wantCountry, c.wantSource, c.wantRegion)
		}
	}
}

func TestCountryForRegionAcceptsZones(t *testing.T) {
	for in, want := range map[string]string{
		"eu-west-1a":     "IE",
		"europe-west2-b": "GB",
		"uksouth":        "GB",
		"uksouth-2":      "GB",
		"not-a-region":   "",
		"":               "",
	} {
		if got := CountryForRegion(in); got != want {
			t.Errorf("CountryForRegion(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestResidencyPolicyParsing(t *testing.T) {
	ns := corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name:        "payments",
		Labels:      map[string]string{LabelDataResidency: "DE"},
		Annotations: map[string]string{LabelDataResidency: "ie, gb;UK, bogus"},
	}}
	if got, want := residencyPolicy(ns), []string{"GB", "IE"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("annotation policy = %v, want %v", got, want)
	}
	ns.Annotations = nil
	ns.Labels[LabelDataResidency] = "GB.IE"
	if got, want := residencyPolicy(ns), []string{"GB", "IE"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("label policy = %v, want %v", got, want)
	}
}

func TestBuildResidencyReport(t *testing.T) {
	nodes := []corev1.Node{
		residencyNode("lon-1", map[string]string{LabelCountry: "GB", corev1.LabelTopologyZone: "lon-a"}),
		residencyNode("dub-1", map[string]string{corev1.LabelTopologyRegion: "eu-west-1"}),
		residencyNode("onprem-1", nil),
	}
	namespaces := []corev1.Namespace{
		{ObjectMeta: metav1.ObjectMeta{Name: "payments", Annotations: map[string]string{LabelDataResidency: "GB"}}},
		{ObjectMeta: metav1.ObjectMeta{Name: "web"}},
	}
	done := residencyPod("payments", "migrate-x", "dub-1", "", "")
	done.Status.Phase = corev1.PodSucceeded
	pods := []corev1.Pod{
		residencyPod("payments", "api-7d9f-aaa", "lon-1", "api-7d9f", "7d9f"),
		residencyPod("payments", "api-7d9f-bbb", "dub-1", "api-7d9f", "7d9f"),
		residencyPod("payments", "ledger-0", "onprem-1", "", ""),
		residencyPod("payments", "queued", "", "", ""),
		residencyPod("web", "site-1", "dub-1", "", ""),
		done,
	}

	r := buildResidencyReport(residencyInputs{nodes: nodes, pods: pods, namespaces: namespaces})

	if len(r.Pods) != 5 {
		t.Fatalf("got %d pods, want 5 (succeeded pod skipped)", len(r.Pods))
	}
	status := map[string]string{}
	for _, p := range r.Pods {
		status[p.Name] = p.Status
	}
	want := map[string]string{
		"api-7d9f-aaa": ResidencyCompliant,
		"api-7d9f-bbb": ResidencyViolation,
		"ledger-0":     ResidencyUnverified,
		"queued":       ResidencyUnassigned,
		"site-1":       ResidencyNoPolicy,
	}
	if !reflect.DeepEqual(status, want) {
		t.Fatalf("pod statuses = %v, want %v", status, want)
	}

	var api *WorkloadLocation
	for i := range r.Workloads {
		if r.Workloads[i].Kind == "Deployment" && r.Workloads[i].Name == "api" {
			api = &r.Workloads[i]
		}
	}
	if api == nil {
		t.Fatalf("Deployment api missing from workloads: %+v", r.Workloads)
	}
	if api.Pods != 2 || api.Status != ResidencyViolation ||
		!reflect.DeepEqual(api.Countries, []string{"GB", "IE"}) ||
		!reflect.DeepEqual(api.Nodes, []string{"dub-1", "lon-1"}) {
		t.Fatalf("api workload = %+v", *api)
	}

	counts := map[string]int{}
	for _, n := range r.Nodes {
		counts[n.Node] = n.PodCount
	}
	if !reflect.DeepEqual(counts, map[string]int{"lon-1": 1, "dub-1": 2, "onprem-1": 1}) {
		t.Fatalf("node pod counts = %v", counts)
	}
	if !reflect.DeepEqual(r.Policies, map[string][]string{"payments": {"GB"}}) {
		t.Fatalf("policies = %v", r.Policies)
	}
}

func pinnedPV(name string, key string, values ...string) corev1.PersistentVolume {
	pv := corev1.PersistentVolume{ObjectMeta: metav1.ObjectMeta{Name: name}}
	pv.Spec.NodeAffinity = &corev1.VolumeNodeAffinity{Required: &corev1.NodeSelector{
		NodeSelectorTerms: []corev1.NodeSelectorTerm{{MatchExpressions: []corev1.NodeSelectorRequirement{
			{Key: key, Operator: corev1.NodeSelectorOpIn, Values: values},
		}}},
	}}
	return pv
}

func claim(ns, name, volume, class string) corev1.PersistentVolumeClaim {
	c := corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name}}
	c.Spec.VolumeName = volume
	if class != "" {
		c.Spec.StorageClassName = &class
	}
	return c
}

func mountClaim(p corev1.Pod, claimName string) corev1.Pod {
	p.Spec.Volumes = append(p.Spec.Volumes, corev1.Volume{
		Name:         claimName,
		VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claimName}},
	})
	return p
}

func TestVolumeLocations(t *testing.T) {
	nodes := []corev1.Node{
		residencyNode("lon-1", map[string]string{LabelCountry: "GB"}),
	}
	nfs := corev1.PersistentVolume{ObjectMeta: metav1.ObjectMeta{Name: "pv-nfs"}}
	nfs.Spec.NFS = &corev1.NFSVolumeSource{Server: "10.0.0.5", Path: "/data"}
	labelled := corev1.PersistentVolume{ObjectMeta: metav1.ObjectMeta{Name: "pv-labelled", Labels: map[string]string{LabelCountry: "fr"}}}
	pvs := []corev1.PersistentVolume{
		pinnedPV("pv-local", corev1.LabelHostname, "lon-1"),
		pinnedPV("pv-ebs", "topology.ebs.csi.aws.com/zone", "eu-west-1b"),
		pinnedPV("pv-split", corev1.LabelTopologyZone, "eu-west-1a", "eu-west-2a"),
		nfs,
		labelled,
	}
	classes := []storagev1.StorageClass{
		{ObjectMeta: metav1.ObjectMeta{Name: "nfs-gb", Annotations: map[string]string{LabelCountry: "GB"}}},
	}
	pvcs := []corev1.PersistentVolumeClaim{
		claim("payments", "local", "pv-local", "local-path"),
		claim("payments", "ebs", "pv-ebs", "gp3"),
		claim("payments", "split", "pv-split", ""),
		claim("payments", "nfs-plain", "pv-nfs", "nfs"),
		claim("payments", "nfs-class", "pv-nfs", "nfs-gb"),
		claim("payments", "labelled", "pv-labelled", ""),
		claim("payments", "pending", "", "gp3"),
	}
	namespaces := []corev1.Namespace{
		{ObjectMeta: metav1.ObjectMeta{Name: "payments", Annotations: map[string]string{LabelDataResidency: "GB"}}},
	}
	pods := []corev1.Pod{
		mountClaim(mountClaim(residencyPod("payments", "db-0", "lon-1", "", ""), "local"), "ebs"),
	}
	pods[0].OwnerReferences = []metav1.OwnerReference{{Kind: "StatefulSet", Name: "db", Controller: boolPtr(true)}}

	r := buildResidencyReport(residencyInputs{nodes: nodes, pods: pods, namespaces: namespaces, pvcs: pvcs, pvs: pvs, classes: classes})

	got := map[string][3]string{}
	for _, v := range r.Volumes {
		got[v.Claim] = [3]string{v.Country, v.CountrySource, v.Status}
	}
	want := map[string][3]string{
		"local":     {"GB", SourceLabel, ResidencyCompliant},
		"ebs":       {"IE", SourceInferred, ResidencyViolation},
		"split":     {"", SourceUnknown, ResidencyUnverified},
		"nfs-plain": {"", SourceUnknown, ResidencyUnverified},
		"nfs-class": {"GB", SourceLabel, ResidencyCompliant},
		"labelled":  {"FR", SourceLabel, ResidencyViolation},
		"pending":   {"", SourceUnknown, ResidencyUnassigned},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("volumes:\n got  %v\n want %v", got, want)
	}

	if len(r.Workloads) != 1 {
		t.Fatalf("workloads = %+v", r.Workloads)
	}
	db := r.Workloads[0]
	// The pod runs in GB, but one of its disks is in Ireland.
	if !reflect.DeepEqual(db.Countries, []string{"GB"}) ||
		!reflect.DeepEqual(db.VolumeCountries, []string{"GB", "IE"}) ||
		db.Volumes != 2 || db.Status != ResidencyViolation {
		t.Fatalf("db workload = %+v", db)
	}
	for _, v := range r.Volumes {
		if v.Claim == "local" && !reflect.DeepEqual(v.UsedBy, []string{"StatefulSet/db"}) {
			t.Fatalf("local used_by = %v", v.UsedBy)
		}
		if v.Claim == "local" && v.Node != "lon-1" {
			t.Fatalf("local node = %q", v.Node)
		}
	}
}

func boolPtr(b bool) *bool { return &b }
