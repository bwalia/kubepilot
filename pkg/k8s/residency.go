package k8s

import (
	"context"
	"fmt"
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Data residency: where every pod physically runs (node → zone → region →
// country), and whether that is somewhere it is allowed to be.
//
// Kubernetes records region and zone (topology.kubernetes.io/*) but has no
// notion of country, and on-prem clusters usually set neither. So each fact
// carries its source, and the dashboard can say "GB (from label)" vs. "IE
// (inferred from eu-west-1)" vs. "unknown — label this node".
const (
	// LabelCountry is an explicit ISO 3166-1 alpha-2 country code on a node.
	// It always wins over anything inferred from the region.
	LabelCountry = "kubepilot.io/country"
	// LabelRegion and LabelZone let on-prem nodes name their site when the
	// cloud provider does not set the well-known labels.
	LabelRegion = "kubepilot.io/region"
	LabelZone   = "kubepilot.io/zone"
	// LabelDataResidency, on a namespace (label or annotation), lists the
	// country codes its pods may run in, e.g. "GB" or "GB,IE". A pod on a node
	// outside that list is a violation; a pod on a node with no known country
	// cannot be verified.
	LabelDataResidency = "kubepilot.io/data-residency"
)

// Where a residency fact came from.
const (
	SourceLabel    = "label"
	SourceInferred = "inferred"
	SourceUnknown  = "unknown"
)

// Per-pod residency status against its namespace's policy.
const (
	ResidencyCompliant  = "compliant"
	ResidencyViolation  = "violation"
	ResidencyUnverified = "unverified"
	ResidencyNoPolicy   = "no_policy"
	ResidencyUnassigned = "unscheduled"
)

// NodeLocation is where one node is.
type NodeLocation struct {
	Node          string `json:"node"`
	Ready         bool   `json:"ready"`
	ControlPlane  bool   `json:"control_plane"`
	Provider      string `json:"provider,omitempty"`
	Region        string `json:"region,omitempty"`
	Zone          string `json:"zone,omitempty"`
	Country       string `json:"country,omitempty"`
	CountrySource string `json:"country_source"`
	InstanceType  string `json:"instance_type,omitempty"`
	PodCount      int    `json:"pod_count"`
}

// PodLocation is where one pod runs and whether it may run there.
type PodLocation struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
	OwnerKind string `json:"owner_kind,omitempty"`
	OwnerName string `json:"owner_name,omitempty"`
	Phase     string `json:"phase"`
	Node      string `json:"node,omitempty"`
	Region    string `json:"region,omitempty"`
	Zone      string `json:"zone,omitempty"`
	Country   string `json:"country,omitempty"`
	// Allowed is the namespace policy, empty when there is none.
	Allowed []string `json:"allowed,omitempty"`
	Status  string   `json:"status"`
}

// WorkloadLocation rolls an app's pods up to the places it spans.
type WorkloadLocation struct {
	Namespace string   `json:"namespace"`
	Kind      string   `json:"kind"`
	Name      string   `json:"name"`
	Pods      int      `json:"pods"`
	Nodes     []string `json:"nodes"`
	Zones     []string `json:"zones"`
	Regions   []string `json:"regions"`
	Countries []string `json:"countries"`
	Allowed   []string `json:"allowed,omitempty"`
	// VolumeCountries are where the app's persistent disks live, which can
	// differ from where its pods run (network storage, cross-zone volumes).
	VolumeCountries []string `json:"volume_countries"`
	// Volumes counts the claims the app mounts; UnknownVolumes those whose
	// location is not known.
	Volumes        int `json:"volumes"`
	UnknownVolumes int `json:"unknown_volumes"`
	// Status is the worst status of the app's pods and volumes:
	// violation > unverified > compliant.
	Status string `json:"status"`
}

// VolumeLocation is where one persistent volume claim's data is stored.
type VolumeLocation struct {
	Namespace    string `json:"namespace"`
	Claim        string `json:"claim"`
	Volume       string `json:"volume,omitempty"`
	StorageClass string `json:"storage_class,omitempty"`
	// Driver is the CSI driver or in-tree type ("nfs", "local", "hostPath").
	Driver   string `json:"driver,omitempty"`
	Capacity string `json:"capacity,omitempty"`
	// Node is set when the volume is pinned to one machine (local-path,
	// hostPath, local PVs): the data lives on that node's disk.
	Node          string `json:"node,omitempty"`
	Region        string `json:"region,omitempty"`
	Zone          string `json:"zone,omitempty"`
	Country       string `json:"country,omitempty"`
	CountrySource string `json:"country_source"`
	// Basis says how the location was worked out, in words for the UI:
	// "pinned to node lon-1", "PV topology", "storage class label", ...
	Basis   string   `json:"basis,omitempty"`
	UsedBy  []string `json:"used_by"`
	Allowed []string `json:"allowed,omitempty"`
	Status  string   `json:"status"`
}

// ResidencyReport is the whole placement picture for one cluster.
type ResidencyReport struct {
	Nodes     []NodeLocation     `json:"nodes"`
	Workloads []WorkloadLocation `json:"workloads"`
	Pods      []PodLocation      `json:"pods"`
	Volumes   []VolumeLocation   `json:"volumes"`
	// Policies maps namespace → allowed countries, for namespaces that have one.
	Policies map[string][]string `json:"policies"`
}

// GetResidencyReport joins pods (in namespace, or all when empty) to the
// location of the node each runs on.
func (c *Client) GetResidencyReport(ctx context.Context, namespace string) (*ResidencyReport, error) {
	nodes, err := c.Core.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("listing nodes: %w", err)
	}
	pods, err := c.Core.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("listing pods in namespace %q: %w", namespace, err)
	}
	var nsList []corev1.Namespace
	if namespace == "" {
		list, err := c.Core.CoreV1().Namespaces().List(ctx, metav1.ListOptions{})
		if err != nil {
			return nil, fmt.Errorf("listing namespaces: %w", err)
		}
		nsList = list.Items
	} else {
		ns, err := c.Core.CoreV1().Namespaces().Get(ctx, namespace, metav1.GetOptions{})
		if err == nil {
			nsList = []corev1.Namespace{*ns}
		}
		// A namespace we cannot read just has no policy; placement still shows.
	}
	in := residencyInputs{nodes: nodes.Items, pods: pods.Items, namespaces: nsList}
	// Storage is best effort: a cluster that will not show us its volumes
	// still gets a pod placement report, with every disk marked unknown.
	if list, err := c.Core.CoreV1().PersistentVolumeClaims(namespace).List(ctx, metav1.ListOptions{}); err == nil {
		in.pvcs = list.Items
	}
	if list, err := c.Core.CoreV1().PersistentVolumes().List(ctx, metav1.ListOptions{}); err == nil {
		in.pvs = list.Items
	}
	if list, err := c.Core.StorageV1().StorageClasses().List(ctx, metav1.ListOptions{}); err == nil {
		in.classes = list.Items
	}
	return buildResidencyReport(in), nil
}

type residencyInputs struct {
	nodes      []corev1.Node
	pods       []corev1.Pod
	namespaces []corev1.Namespace
	pvcs       []corev1.PersistentVolumeClaim
	pvs        []corev1.PersistentVolume
	classes    []storagev1.StorageClass
}

func buildResidencyReport(in residencyInputs) *ResidencyReport {
	nodes, pods, namespaces := in.nodes, in.pods, in.namespaces
	report := &ResidencyReport{
		Nodes:     make([]NodeLocation, 0, len(nodes)),
		Workloads: []WorkloadLocation{},
		Pods:      make([]PodLocation, 0, len(pods)),
		Volumes:   make([]VolumeLocation, 0, len(in.pvcs)),
		Policies:  map[string][]string{},
	}

	for _, ns := range namespaces {
		if allowed := residencyPolicy(ns); len(allowed) > 0 {
			report.Policies[ns.Name] = allowed
		}
	}

	byNode := make(map[string]*NodeLocation, len(nodes))
	for _, n := range nodes {
		loc := nodeLocation(n)
		report.Nodes = append(report.Nodes, loc)
	}
	for i := range report.Nodes {
		byNode[report.Nodes[i].Node] = &report.Nodes[i]
	}

	volumes := volumeLocations(in, byNode, report.Policies)
	byClaim := make(map[string]*VolumeLocation, len(volumes))
	for i := range volumes {
		byClaim[volumes[i].Namespace+"/"+volumes[i].Claim] = &volumes[i]
	}

	type wkey struct{ ns, kind, name string }
	workloads := map[wkey]*WorkloadLocation{}
	var order []wkey

	for i := range pods {
		p := &pods[i]
		// Finished pods hold no data in place and would only clutter the map.
		if p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed {
			continue
		}
		kind, name := podOwner(p)
		pl := PodLocation{
			Name:      p.Name,
			Namespace: p.Namespace,
			OwnerKind: kind,
			OwnerName: name,
			Phase:     string(p.Status.Phase),
			Node:      p.Spec.NodeName,
			Allowed:   report.Policies[p.Namespace],
		}
		if nl := byNode[p.Spec.NodeName]; nl != nil {
			nl.PodCount++
			pl.Region, pl.Zone, pl.Country = nl.Region, nl.Zone, nl.Country
		}
		pl.Status = residencyStatus(pl.Node, pl.Country, pl.Allowed)
		report.Pods = append(report.Pods, pl)

		// Bare pods count as their own workload so nothing is left off the matrix.
		if kind == "" {
			kind, name = "Pod", p.Name
		}
		k := wkey{p.Namespace, kind, name}
		w := workloads[k]
		if w == nil {
			w = &WorkloadLocation{Namespace: p.Namespace, Kind: kind, Name: name, Allowed: pl.Allowed}
			workloads[k] = w
			order = append(order, k)
		}
		w.Pods++
		w.Nodes = appendUnique(w.Nodes, pl.Node)
		w.Zones = appendUnique(w.Zones, pl.Zone)
		w.Regions = appendUnique(w.Regions, pl.Region)
		w.Countries = appendUnique(w.Countries, pl.Country)
		w.Status = worseResidency(w.Status, pl.Status)

		for _, v := range p.Spec.Volumes {
			if v.PersistentVolumeClaim == nil {
				continue
			}
			vl := byClaim[p.Namespace+"/"+v.PersistentVolumeClaim.ClaimName]
			if vl == nil {
				continue
			}
			label := kind + "/" + name
			if !containsString(vl.UsedBy, label) {
				vl.UsedBy = append(vl.UsedBy, label)
				// Count each claim once per app, not once per replica.
				w.Volumes++
				if vl.Country == "" && vl.Volume != "" {
					w.UnknownVolumes++
				}
			}
			w.VolumeCountries = appendUnique(w.VolumeCountries, vl.Country)
			w.Status = worseResidency(w.Status, vl.Status)
		}
	}

	for _, v := range volumes {
		sort.Strings(v.UsedBy)
		report.Volumes = append(report.Volumes, v)
	}

	for _, k := range order {
		w := workloads[k]
		for _, s := range [][]string{w.Nodes, w.Zones, w.Regions, w.Countries, w.VolumeCountries} {
			sort.Strings(s)
		}
		report.Workloads = append(report.Workloads, *w)
	}
	sort.Slice(report.Workloads, func(i, j int) bool {
		a, b := report.Workloads[i], report.Workloads[j]
		if a.Namespace != b.Namespace {
			return a.Namespace < b.Namespace
		}
		return a.Name < b.Name
	})
	sort.Slice(report.Nodes, func(i, j int) bool { return report.Nodes[i].Node < report.Nodes[j].Node })
	return report
}

func nodeLocation(n corev1.Node) NodeLocation {
	l := n.Labels
	loc := NodeLocation{
		Node:         n.Name,
		Region:       firstLabel(l, LabelRegion, corev1.LabelTopologyRegion, corev1.LabelFailureDomainBetaRegion),
		Zone:         firstLabel(l, LabelZone, corev1.LabelTopologyZone, corev1.LabelFailureDomainBetaZone),
		InstanceType: firstLabel(l, corev1.LabelInstanceTypeStable, corev1.LabelInstanceType),
		Provider:     providerFromID(n.Spec.ProviderID),
	}
	for _, r := range nodeRoles(n) {
		if r == "control-plane" || r == "master" {
			loc.ControlPlane = true
		}
	}
	for _, c := range n.Status.Conditions {
		if c.Type == corev1.NodeReady {
			loc.Ready = c.Status == corev1.ConditionTrue
		}
	}
	switch {
	case normalizeCountry(l[LabelCountry]) != "":
		loc.Country, loc.CountrySource = normalizeCountry(l[LabelCountry]), SourceLabel
	case CountryForRegion(loc.Region) != "":
		loc.Country, loc.CountrySource = CountryForRegion(loc.Region), SourceInferred
	default:
		loc.CountrySource = SourceUnknown
	}
	return loc
}

// residencyPolicy reads a namespace's allowed countries from its label or
// annotation. Labels cannot hold commas, so a label uses "." or "_" between
// codes ("GB.IE"); the annotation may use commas or spaces too.
func residencyPolicy(ns corev1.Namespace) []string {
	raw := ns.Annotations[LabelDataResidency]
	if raw == "" {
		raw = ns.Labels[LabelDataResidency]
	}
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '.' || r == '_' || r == ' ' || r == ';'
	})
	var out []string
	for _, f := range fields {
		if c := normalizeCountry(f); c != "" {
			out = appendUnique(out, c)
		}
	}
	sort.Strings(out)
	return out
}

func residencyStatus(node, country string, allowed []string) string {
	switch {
	case node == "":
		return ResidencyUnassigned
	case len(allowed) == 0:
		return ResidencyNoPolicy
	case country == "":
		return ResidencyUnverified
	}
	for _, a := range allowed {
		if a == country {
			return ResidencyCompliant
		}
	}
	return ResidencyViolation
}

var residencyRank = map[string]int{
	"":                  0,
	ResidencyNoPolicy:   1,
	ResidencyUnassigned: 2,
	ResidencyCompliant:  3,
	ResidencyUnverified: 4,
	ResidencyViolation:  5,
}

func worseResidency(a, b string) string {
	if residencyRank[b] > residencyRank[a] {
		return b
	}
	return a
}

// Topology keys a PV's node affinity may carry. CSI drivers use their own
// key for the same idea, so each list covers the common ones.
var (
	pvZoneKeys = []string{
		corev1.LabelTopologyZone, corev1.LabelFailureDomainBetaZone, LabelZone,
		"topology.ebs.csi.aws.com/zone", "topology.gke.io/zone",
		"topology.disk.csi.azure.com/zone", "topology.cinder.csi.openstack.org/zone",
	}
	pvRegionKeys = []string{
		corev1.LabelTopologyRegion, corev1.LabelFailureDomainBetaRegion, LabelRegion,
	}
)

// volumeLocations works out where each claim's data is stored. In order:
//  1. pinned to one node (local-path, local, hostPath): that node's location;
//  2. kubepilot.io/country (and region/zone) on the PV itself;
//  3. zone/region from the PV's node affinity or topology labels;
//  4. kubepilot.io/country on the storage class (e.g. an NFS server in GB);
//  5. unknown — typical of network storage with no topology.
func volumeLocations(in residencyInputs, byNode map[string]*NodeLocation, policies map[string][]string) []VolumeLocation {
	pvs := make(map[string]*corev1.PersistentVolume, len(in.pvs))
	for i := range in.pvs {
		pvs[in.pvs[i].Name] = &in.pvs[i]
	}
	classes := make(map[string]*storagev1.StorageClass, len(in.classes))
	for i := range in.classes {
		classes[in.classes[i].Name] = &in.classes[i]
	}

	out := make([]VolumeLocation, 0, len(in.pvcs))
	for _, pvc := range in.pvcs {
		v := VolumeLocation{
			Namespace:     pvc.Namespace,
			Claim:         pvc.Name,
			Volume:        pvc.Spec.VolumeName,
			UsedBy:        []string{},
			Allowed:       policies[pvc.Namespace],
			CountrySource: SourceUnknown,
		}
		if pvc.Spec.StorageClassName != nil {
			v.StorageClass = *pvc.Spec.StorageClassName
		}
		if q, ok := pvc.Status.Capacity[corev1.ResourceStorage]; ok {
			v.Capacity = q.String()
		} else if q, ok := pvc.Spec.Resources.Requests[corev1.ResourceStorage]; ok {
			v.Capacity = q.String()
		}
		pv := pvs[v.Volume]
		if pv != nil {
			if v.StorageClass == "" {
				v.StorageClass = pv.Spec.StorageClassName
			}
			v.Driver = pvDriver(pv)
			locateVolume(&v, pv, byNode)
		}
		if v.Country == "" {
			if sc := classes[v.StorageClass]; sc != nil {
				if c := normalizeCountry(firstNonEmpty(sc.Labels[LabelCountry], sc.Annotations[LabelCountry])); c != "" {
					v.Country, v.CountrySource = c, SourceLabel
					v.Basis = "storage class " + sc.Name + " label"
					if v.Region == "" {
						v.Region = firstNonEmpty(sc.Labels[LabelRegion], sc.Annotations[LabelRegion])
					}
				}
			}
		}
		if v.Country == "" && v.Basis == "" && pv != nil {
			v.Basis = "no topology on the volume (network storage?)"
		}
		// An unbound claim has no data anywhere yet.
		placed := v.Volume
		if pv == nil {
			placed = ""
		}
		v.Status = residencyStatus(placed, v.Country, v.Allowed)
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Namespace != out[j].Namespace {
			return out[i].Namespace < out[j].Namespace
		}
		return out[i].Claim < out[j].Claim
	})
	return out
}

func locateVolume(v *VolumeLocation, pv *corev1.PersistentVolume, byNode map[string]*NodeLocation) {
	terms := pvAffinityValues(pv)

	if hosts := terms[corev1.LabelHostname]; len(hosts) == 1 {
		v.Node = hosts[0]
		v.Basis = "pinned to node " + v.Node
		if nl := byNode[v.Node]; nl != nil {
			v.Region, v.Zone = nl.Region, nl.Zone
			v.Country, v.CountrySource = nl.Country, nl.CountrySource
		}
		return
	}

	pick := func(keys []string) string {
		for _, k := range keys {
			if vals := terms[k]; len(vals) > 0 {
				return strings.Join(vals, ", ")
			}
			if l := strings.TrimSpace(pv.Labels[k]); l != "" {
				return l
			}
		}
		return ""
	}
	v.Zone = pick(pvZoneKeys)
	v.Region = pick(pvRegionKeys)

	if c := normalizeCountry(firstNonEmpty(pv.Labels[LabelCountry], pv.Annotations[LabelCountry])); c != "" {
		v.Country, v.CountrySource, v.Basis = c, SourceLabel, "volume label"
		return
	}
	if c := countryForAll(v.Region); c != "" {
		v.Country, v.CountrySource, v.Basis = c, SourceInferred, "volume region"
		return
	}
	if c := countryForAll(v.Zone); c != "" {
		v.Country, v.CountrySource, v.Basis = c, SourceInferred, "volume zone"
		return
	}
	if v.Zone != "" || v.Region != "" {
		v.Basis = "volume topology"
	}
}

// countryForAll infers one country from a comma-joined list of regions or
// zones, and only when every entry agrees: a volume that may be in GB or IE
// has no single country.
func countryForAll(joined string) string {
	if joined == "" {
		return ""
	}
	var country string
	for _, part := range strings.Split(joined, ",") {
		c := CountryForRegion(part)
		if c == "" || (country != "" && c != country) {
			return ""
		}
		country = c
	}
	return country
}

// pvAffinityValues flattens a PV's required node affinity to key → values,
// keeping only In terms. Multiple terms are ORed by Kubernetes, so their
// values are merged.
func pvAffinityValues(pv *corev1.PersistentVolume) map[string][]string {
	out := map[string][]string{}
	if pv.Spec.NodeAffinity == nil || pv.Spec.NodeAffinity.Required == nil {
		return out
	}
	for _, term := range pv.Spec.NodeAffinity.Required.NodeSelectorTerms {
		for _, e := range term.MatchExpressions {
			if e.Operator != corev1.NodeSelectorOpIn {
				continue
			}
			for _, val := range e.Values {
				out[e.Key] = appendUnique(out[e.Key], val)
			}
		}
	}
	return out
}

func pvDriver(pv *corev1.PersistentVolume) string {
	switch src := pv.Spec.PersistentVolumeSource; {
	case src.CSI != nil:
		return src.CSI.Driver
	case src.NFS != nil:
		return "nfs (" + src.NFS.Server + ")"
	case src.Local != nil:
		return "local"
	case src.HostPath != nil:
		return "hostPath"
	case src.AWSElasticBlockStore != nil:
		return "aws-ebs"
	case src.GCEPersistentDisk != nil:
		return "gce-pd"
	case src.AzureDisk != nil:
		return "azure-disk"
	case src.AzureFile != nil:
		return "azure-file"
	}
	return ""
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	return ""
}

func containsString(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

func firstLabel(labels map[string]string, keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(labels[k]); v != "" {
			return v
		}
	}
	return ""
}

func appendUnique(s []string, v string) []string {
	if v == "" {
		return s
	}
	for _, x := range s {
		if x == v {
			return s
		}
	}
	return append(s, v)
}

// normalizeCountry accepts an ISO alpha-2 code in any case ("gb", "UK" is
// mapped to GB) and returns "" for anything else.
func normalizeCountry(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	if s == "UK" {
		return "GB"
	}
	if len(s) != 2 || s[0] < 'A' || s[0] > 'Z' || s[1] < 'A' || s[1] > 'Z' {
		return ""
	}
	return s
}

// providerFromID names the cloud from spec.providerID ("aws:///eu-west-1a/i-…").
func providerFromID(id string) string {
	if i := strings.Index(id, "://"); i > 0 {
		return id[:i]
	}
	return ""
}

// CountryForRegion infers the country of a well-known cloud region name.
// It returns "" when the region is not recognised: a guess is worse than
// "unknown" for a compliance view.
func CountryForRegion(region string) string {
	r := strings.ToLower(strings.TrimSpace(region))
	if r == "" {
		return ""
	}
	if c, ok := regionCountry[r]; ok {
		return c
	}
	// Azure zones are the region plus "-1".."-3": "uksouth-2".
	if n := len(r); n > 2 && r[n-2] == '-' && r[n-1] >= '1' && r[n-1] <= '3' {
		if c, ok := regionCountry[r[:n-2]]; ok {
			return c
		}
	}
	// A zone given where a region was expected: "eu-west-1a" (AWS) or
	// "europe-west2-b" (GCP).
	if n := len(r); n > 2 && r[n-1] >= 'a' && r[n-1] <= 'f' {
		base := r[:n-1]
		base = strings.TrimSuffix(base, "-")
		if c, ok := regionCountry[base]; ok {
			return c
		}
	}
	return ""
}

// regionCountry covers the public regions of the major clouds. Regions that
// share a name across clouds (none currently clash) map once.
var regionCountry = map[string]string{
	// AWS
	"us-east-1": "US", "us-east-2": "US", "us-west-1": "US", "us-west-2": "US",
	"us-gov-east-1": "US", "us-gov-west-1": "US",
	"ca-central-1": "CA", "ca-west-1": "CA", "mx-central-1": "MX",
	"sa-east-1": "BR",
	"eu-west-1": "IE", "eu-west-2": "GB", "eu-west-3": "FR",
	"eu-central-1": "DE", "eu-central-2": "CH",
	"eu-north-1": "SE", "eu-south-1": "IT", "eu-south-2": "ES",
	"me-south-1": "BH", "me-central-1": "AE", "il-central-1": "IL",
	"af-south-1": "ZA",
	"ap-east-1":  "HK", "ap-south-1": "IN", "ap-south-2": "IN",
	"ap-northeast-1": "JP", "ap-northeast-2": "KR", "ap-northeast-3": "JP",
	"ap-southeast-1": "SG", "ap-southeast-2": "AU", "ap-southeast-3": "ID",
	"ap-southeast-4": "AU", "ap-southeast-5": "MY", "ap-southeast-7": "TH",
	"cn-north-1": "CN", "cn-northwest-1": "CN",

	// Google Cloud
	"us-central1": "US", "us-east1": "US", "us-east4": "US", "us-east5": "US",
	"us-south1": "US", "us-west1": "US", "us-west2": "US", "us-west3": "US", "us-west4": "US",
	"northamerica-northeast1": "CA", "northamerica-northeast2": "CA", "northamerica-south1": "MX",
	"southamerica-east1": "BR", "southamerica-west1": "CL",
	"europe-west1": "BE", "europe-west2": "GB", "europe-west3": "DE", "europe-west4": "NL",
	"europe-west6": "CH", "europe-west8": "IT", "europe-west9": "FR", "europe-west10": "DE",
	"europe-west12": "IT", "europe-north1": "FI", "europe-north2": "SE",
	"europe-central2": "PL", "europe-southwest1": "ES",
	"me-west1": "IL", "me-central1": "QA", "me-central2": "SA",
	"africa-south1": "ZA",
	"asia-east1":    "TW", "asia-east2": "HK", "asia-northeast1": "JP", "asia-northeast2": "JP",
	"asia-northeast3": "KR", "asia-south1": "IN", "asia-south2": "IN",
	"asia-southeast1": "SG", "asia-southeast2": "ID",
	"australia-southeast1": "AU", "australia-southeast2": "AU",

	// Azure
	"eastus": "US", "eastus2": "US", "centralus": "US", "northcentralus": "US",
	"southcentralus": "US", "westcentralus": "US", "westus": "US", "westus2": "US", "westus3": "US",
	"canadacentral": "CA", "canadaeast": "CA", "mexicocentral": "MX",
	"brazilsouth": "BR", "brazilsoutheast": "BR",
	"northeurope": "IE", "westeurope": "NL",
	"uksouth": "GB", "ukwest": "GB",
	"francecentral": "FR", "francesouth": "FR",
	"germanywestcentral": "DE", "germanynorth": "DE",
	"switzerlandnorth": "CH", "switzerlandwest": "CH",
	"norwayeast": "NO", "norwaywest": "NO", "swedencentral": "SE",
	"polandcentral": "PL", "italynorth": "IT", "spaincentral": "ES",
	"uaenorth": "AE", "uaecentral": "AE", "qatarcentral": "QA", "israelcentral": "IL",
	"southafricanorth": "ZA", "southafricawest": "ZA",
	"eastasia": "HK", "southeastasia": "SG",
	"japaneast": "JP", "japanwest": "JP", "koreacentral": "KR", "koreasouth": "KR",
	"centralindia": "IN", "southindia": "IN", "westindia": "IN",
	"australiaeast": "AU", "australiasoutheast": "AU", "australiacentral": "AU",
	"newzealandnorth": "NZ",

	// DigitalOcean
	"nyc1": "US", "nyc2": "US", "nyc3": "US", "sfo1": "US", "sfo2": "US", "sfo3": "US",
	"atl1": "US", "tor1": "CA", "lon1": "GB", "ams2": "NL", "ams3": "NL",
	"fra1": "DE", "blr1": "IN", "sgp1": "SG", "syd1": "AU",

	// Hetzner
	"fsn1": "DE", "nbg1": "DE", "hel1": "FI", "ash": "US", "hil": "US", "sin": "SG",
	"eu-central": "DE", "us-east": "US", "us-west": "US", "ap-southeast": "SG",

	// Linode / Akamai
	"eu-west": "GB", "ap-south": "SG", "ap-northeast": "JP", "ap-west": "IN",
	"ca-central": "CA", "us-central": "US", "us-southeast": "US",
	"de-fra-2": "DE", "gb-lon": "GB", "fr-par": "FR", "nl-ams": "NL", "se-sto": "SE",
	"it-mil": "IT", "es-mad": "ES", "in-maa": "IN", "jp-osa": "JP", "id-cgk": "ID",
	"br-gru": "BR", "us-iad": "US", "us-ord": "US", "us-sea": "US", "us-lax": "US", "us-mia": "US",

	// OVHcloud / Scaleway
	"gra": "FR", "sbg": "FR", "rbx": "FR", "waw": "PL", "bhs": "CA",
	"fr-par-1": "FR", "fr-par-2": "FR", "nl-ams-1": "NL", "pl-waw-1": "PL",
}
