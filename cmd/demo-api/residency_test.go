package main

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/kubepilot/kubepilot/pkg/k8s"
)

// The demo builds the residency JSON by hand; decoding it into the real type
// with unknown fields rejected catches any drift from the real endpoint.
func TestResidencyMatchesRealShape(t *testing.T) {
	for _, at := range sampleTimes() {
		code, body := get(t, testServer(at), "GET", "/api/v1/clusters/residency")
		if code != 200 {
			t.Fatalf("HTTP %d", code)
		}
		dec := json.NewDecoder(bytes.NewReader(body))
		dec.DisallowUnknownFields()
		var r k8s.ResidencyReport
		if err := dec.Decode(&r); err != nil {
			t.Fatalf("%s: does not decode as k8s.ResidencyReport: %v", at, err)
		}

		if len(r.Nodes) != len(nodes) {
			t.Fatalf("nodes = %d, want %d", len(r.Nodes), len(nodes))
		}
		total := 0
		for _, n := range r.Nodes {
			total += n.PodCount
			if n.Country != "GB" || n.CountrySource != k8s.SourceInferred {
				t.Errorf("node %s: country %q (%s), want GB inferred", n.Node, n.Country, n.CountrySource)
			}
		}
		placed := 0
		for _, p := range r.Pods {
			if p.Node != "" {
				placed++
			}
		}
		if total != placed {
			t.Errorf("node pod counts sum to %d, but %d pods are on a node", total, placed)
		}

		status := map[string]string{}
		for _, w := range r.Workloads {
			status[w.Namespace+"/"+w.Name] = w.Status
		}
		for name, want := range map[string]string{
			"payments/checkout-api":    k8s.ResidencyCompliant,
			"payments/payment-gateway": k8s.ResidencyUnverified, // NFS archive share, no topology
			"data/postgres":            k8s.ResidencyCompliant,
			"storefront/web-frontend":  k8s.ResidencyNoPolicy,
		} {
			if status[name] != want {
				t.Errorf("%s: status %q, want %q", name, status[name], want)
			}
		}

		var ebs, local, nfs int
		for _, v := range r.Volumes {
			switch v.Driver {
			case "ebs.csi.aws.com":
				ebs++
				if v.Country != "GB" || v.Zone == "" || len(v.UsedBy) != 1 {
					t.Errorf("EBS volume %s/%s: %+v", v.Namespace, v.Claim, v)
				}
			case "local":
				local++
				// Pinned to its node even when the pod is Pending.
				if v.Node == "" || v.Zone == "" || v.Country != "GB" || v.Status != k8s.ResidencyCompliant {
					t.Errorf("local volume %s/%s: %+v", v.Namespace, v.Claim, v)
				}
				if v.Claim == "data-postgres-1" && v.Node != "kp-worker-4" {
					t.Errorf("data-postgres-1 on %q, want kp-worker-4", v.Node)
				}
			default:
				nfs++
				if v.Country != "" || v.Status != k8s.ResidencyUnverified {
					t.Errorf("NFS volume %s/%s: %+v", v.Namespace, v.Claim, v)
				}
			}
		}
		// EBS: redis 1 + elasticsearch 3 + kafka 3 + prometheus 1; local: postgres 2
		if ebs != 8 || local != 2 || nfs != 1 {
			t.Errorf("volumes: %d EBS, %d local, %d NFS; want 8, 2 and 1", ebs, local, nfs)
		}
	}
}

func TestResidencyNamespaceFilter(t *testing.T) {
	_, body := get(t, testServer(sampleTimes()[0]), "GET", "/api/v1/clusters/residency?namespace=data")
	var r k8s.ResidencyReport
	if err := json.Unmarshal(body, &r); err != nil {
		t.Fatal(err)
	}
	for _, p := range r.Pods {
		if p.Namespace != "data" {
			t.Fatalf("pod %s/%s leaked through the namespace filter", p.Namespace, p.Name)
		}
	}
	for _, v := range r.Volumes {
		if v.Namespace != "data" {
			t.Fatalf("volume %s/%s leaked through the namespace filter", v.Namespace, v.Claim)
		}
	}
	if len(r.Policies) != 1 || r.Policies["data"][0] != "GB" {
		t.Fatalf("policies = %v, want only data", r.Policies)
	}
}
