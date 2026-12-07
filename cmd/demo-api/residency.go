package main

// residency.go — GET /api/v1/clusters/residency for the simulated cluster.
//
// The real endpoint (pkg/k8s/residency.go) builds this from Kubernetes
// objects; this binary deliberately has no Kubernetes client, so it builds the
// same JSON from the simulation. TestResidencyMatchesRealShape decodes it into
// the real type to keep the two in step.
//
// The story it tells: an AWS London cluster, so every node and EBS volume is
// inferred to be in GB from eu-west-2. payments and data are GB-only, and are
// compliant — except one NFS archive share mounted by payment-gateway, which
// has no topology, so its country is unknown and the app is "unverified".

import (
	"net/http"
	"sort"
)

const demoRegion = "eu-west-2"

// demoPolicies are the namespaces' kubepilot.io/data-residency policies.
var demoPolicies = map[string][]string{
	"payments": {"GB"},
	"data":     {"GB"},
}

// statefulDisk is the volumeClaimTemplate size of each StatefulSet.
var statefulDisk = map[string]string{
	"redis-cart":     "8Gi",
	"elasticsearch":  "100Gi",
	"postgres":       "200Gi",
	"kafka":          "250Gi",
	"prometheus-k8s": "100Gi",
}

type demoVolume struct {
	Namespace     string   `json:"namespace"`
	Claim         string   `json:"claim"`
	Volume        string   `json:"volume,omitempty"`
	StorageClass  string   `json:"storage_class,omitempty"`
	Driver        string   `json:"driver,omitempty"`
	Capacity      string   `json:"capacity,omitempty"`
	Node          string   `json:"node,omitempty"`
	Region        string   `json:"region,omitempty"`
	Zone          string   `json:"zone,omitempty"`
	Country       string   `json:"country,omitempty"`
	CountrySource string   `json:"country_source"`
	Basis         string   `json:"basis,omitempty"`
	UsedBy        []string `json:"used_by"`
	Allowed       []string `json:"allowed,omitempty"`
	Status        string   `json:"status"`
}

type demoWorkload struct {
	Namespace       string   `json:"namespace"`
	Kind            string   `json:"kind"`
	Name            string   `json:"name"`
	Pods            int      `json:"pods"`
	Nodes           []string `json:"nodes"`
	Zones           []string `json:"zones"`
	Regions         []string `json:"regions"`
	Countries       []string `json:"countries"`
	Allowed         []string `json:"allowed,omitempty"`
	VolumeCountries []string `json:"volume_countries"`
	Volumes         int      `json:"volumes"`
	UnknownVolumes  int      `json:"unknown_volumes"`
	Status          string   `json:"status"`
}

func residencyStatus(placed bool, country string, allowed []string) string {
	switch {
	case !placed:
		return "unscheduled"
	case len(allowed) == 0:
		return "no_policy"
	case country == "":
		return "unverified"
	}
	for _, a := range allowed {
		if a == country {
			return "compliant"
		}
	}
	return "violation"
}

var residencyRank = map[string]int{"": 0, "no_policy": 1, "unscheduled": 2, "compliant": 3, "unverified": 4, "violation": 5}

func worse(a, b string) string {
	if residencyRank[b] > residencyRank[a] {
		return b
	}
	return a
}

func addUnique(s []string, v string) []string {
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

func (s *server) handleResidency(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, buildDemoResidency(s.snap(), r.URL.Query().Get("namespace")))
}

func buildDemoResidency(snap snapshot, ns string) map[string]any {
	zoneOf := map[string]string{}
	podCount := map[string]int{}
	for _, n := range nodes {
		zoneOf[n.Name] = n.Zone
	}

	policies := map[string][]string{}
	for name, allowed := range demoPolicies {
		if nsMatch(ns, name) {
			policies[name] = allowed
		}
	}

	type wkey struct{ ns, kind, name string }
	wls := map[wkey]*demoWorkload{}
	var order []wkey
	pods := make([]map[string]any, 0, len(snap.Pods))
	volumes := []*demoVolume{}
	byClaim := map[string]*demoVolume{}

	addVolume := func(v *demoVolume) {
		v.Allowed = demoPolicies[v.Namespace]
		v.Status = residencyStatus(v.Volume != "", v.Country, v.Allowed)
		volumes = append(volumes, v)
		byClaim[v.Namespace+"/"+v.Claim] = v
	}

	// The archive share: NFS has no topology, so nothing says where it is.
	if nsMatch(ns, "payments") {
		addVolume(&demoVolume{
			Namespace: "payments", Claim: "receipts-archive", Volume: "pvc-7c1e4f0a-receipts",
			StorageClass: "nfs-archive", Driver: "nfs (10.20.5.40)", Capacity: "500Gi",
			CountrySource: "unknown", Basis: "no topology on the volume (network storage?)", UsedBy: []string{},
		})
	}

	for _, p := range snap.Pods {
		if !nsMatch(ns, p.Namespace) || p.Phase == "Succeeded" || p.Phase == "Failed" {
			continue
		}
		wl := p.Workload
		zone := zoneOf[p.Node]
		country := ""
		if p.Node != "" {
			podCount[p.Node]++
			country = "GB"
		}
		allowed := demoPolicies[p.Namespace]
		status := residencyStatus(p.Node != "", country, allowed)
		region := ""
		if p.Node != "" {
			region = demoRegion
		}
		pj := map[string]any{
			"name": p.Name, "namespace": p.Namespace, "owner_kind": wl.Kind, "owner_name": wl.Name,
			"phase": p.Phase, "node": p.Node, "region": region, "zone": zone, "country": country, "status": status,
		}
		if len(allowed) > 0 {
			pj["allowed"] = allowed
		}
		pods = append(pods, pj)

		k := wkey{p.Namespace, wl.Kind, wl.Name}
		w := wls[k]
		if w == nil {
			w = &demoWorkload{Namespace: p.Namespace, Kind: wl.Kind, Name: wl.Name, Allowed: allowed}
			wls[k] = w
			order = append(order, k)
		}
		w.Pods++
		w.Nodes = addUnique(w.Nodes, p.Node)
		w.Zones = addUnique(w.Zones, zone)
		w.Regions = addUnique(w.Regions, region)
		w.Countries = addUnique(w.Countries, country)
		w.Status = worse(w.Status, status)

		// One volume per StatefulSet replica, on that replica's home node — which
		// holds even while the pod is Pending (postgres-1 during disk pressure).
		var claims []string
		if size, ok := statefulDisk[wl.Name]; ok && wl.Kind == "StatefulSet" {
			claim := "data-" + p.Name
			home := statefulNode(wl.Name, p.Index)
			v := &demoVolume{
				Namespace: p.Namespace, Claim: claim, Volume: "pvc-" + k8sSuffix(8, p.Namespace, claim),
				Capacity: size, Region: demoRegion, Zone: zoneOf[home], Country: "GB", CountrySource: "inferred",
				UsedBy: []string{},
			}
			if wl.Name == "postgres" {
				// local-path: the data is on the node's own disk.
				v.StorageClass, v.Driver, v.Node, v.Basis = "local-path", "local", home, "pinned to node "+home
			} else {
				v.StorageClass, v.Driver, v.Basis = "gp3", "ebs.csi.aws.com", "volume zone"
			}
			addVolume(v)
			claims = append(claims, claim)
		}
		if wl.Name == "payment-gateway" {
			claims = append(claims, "receipts-archive")
		}
		for _, c := range claims {
			v := byClaim[p.Namespace+"/"+c]
			if v == nil {
				continue
			}
			label := wl.Kind + "/" + wl.Name
			if !containsStr(v.UsedBy, label) {
				v.UsedBy = append(v.UsedBy, label)
				w.Volumes++
				if v.Country == "" {
					w.UnknownVolumes++
				}
			}
			w.VolumeCountries = addUnique(w.VolumeCountries, v.Country)
			w.Status = worse(w.Status, v.Status)
		}
	}

	nodeOut := make([]map[string]any, 0, len(nodes))
	for _, n := range nodes {
		nodeOut = append(nodeOut, map[string]any{
			"node": n.Name, "ready": snap.NodeStats[n.Name].Ready, "control_plane": n.ControlPlane,
			"provider": "aws", "region": demoRegion, "zone": n.Zone, "country": "GB",
			"country_source": "inferred", "instance_type": n.Instance, "pod_count": podCount[n.Name],
		})
	}

	workloadOut := make([]*demoWorkload, 0, len(order))
	for _, k := range order {
		w := wls[k]
		for _, s := range [][]string{w.Nodes, w.Zones, w.Regions, w.Countries, w.VolumeCountries} {
			sort.Strings(s)
		}
		workloadOut = append(workloadOut, w)
	}
	sort.Slice(workloadOut, func(i, j int) bool {
		a, b := workloadOut[i], workloadOut[j]
		if a.Namespace != b.Namespace {
			return a.Namespace < b.Namespace
		}
		return a.Name < b.Name
	})
	sort.Slice(volumes, func(i, j int) bool {
		if volumes[i].Namespace != volumes[j].Namespace {
			return volumes[i].Namespace < volumes[j].Namespace
		}
		return volumes[i].Claim < volumes[j].Claim
	})

	return map[string]any{
		"nodes":     nodeOut,
		"workloads": workloadOut,
		"pods":      pods,
		"volumes":   volumes,
		"policies":  policies,
	}
}

func containsStr(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}
