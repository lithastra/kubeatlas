// Copyright 2026 The KubeAtlas Authors
// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/lithastra/kubeatlas/pkg/api"
	"github.com/lithastra/kubeatlas/pkg/graph"
	"github.com/lithastra/kubeatlas/pkg/multicluster"
)

const memberResources = "/api/v1/federation/resources/"

func TestFederationResourceIsolation(t *testing.T) {
	prod := graph.Resource{ClusterID: "prod", Namespace: "app", Kind: "Pod", Name: "api", UID: "one"}
	other := prod
	other.ClusterID, other.UID = "prod-east", "two"
	role := graph.Resource{ClusterID: "prod", Kind: "ClusterRole", Name: "system:node"}
	local := graph.Resource{Namespace: "app", Kind: "Pod", Name: "api"}
	base, _, stop := seedAndServe(t, func(s graph.GraphStore) {
		ctx := context.Background()
		for _, res := range []graph.Resource{prod, other, role, local} {
			if err := s.UpsertResource(ctx, res); err != nil {
				t.Fatal(err)
			}
		}
		for _, peer := range []graph.Resource{role, other, local} {
			for _, e := range []graph.Edge{{From: peer.ID(), To: prod.ID(), Type: graph.EdgeTypeOwns}, {From: prod.ID(), To: peer.ID(), Type: graph.EdgeTypeOwns}} {
				if err := s.UpsertEdge(ctx, e); err != nil {
					t.Fatal(err)
				}
			}
		}
	}, api.WithClusterLister(stubLister{[]string{"prod", "prod-east"}}))
	defer stop()
	for _, tc := range []struct {
		path string
		want graph.Resource
		peer string
	}{
		{"app/Pod/api?cluster=prod", prod, role.ID()},
		{"app/Pod/api?cluster=prod-east", other, ""},
		{"_/ClusterRole/system:node?cluster=prod", role, prod.ID()},
	} {
		resp, body := getWithToken(t, base+memberResources+tc.path, "")
		var d api.ResourceDetailResponse
		var fields map[string]json.RawMessage
		if resp.StatusCode != 200 || json.Unmarshal(body, &fields) != nil || len(fields) != 3 || json.Unmarshal(body, &d) != nil || d.Resource.ID() != tc.want.ID() || d.Resource.UID != tc.want.UID || d.Incoming == nil || d.Outgoing == nil {
			t.Fatalf("%s: %d %s", tc.path, resp.StatusCode, body)
		}
		if tc.peer == "" {
			if len(d.Incoming)+len(d.Outgoing) != 0 {
				t.Fatalf("cross-member edges: %s", body)
			}
		} else if len(d.Incoming) != 1 || len(d.Outgoing) != 1 || d.Incoming[0].From != tc.peer || d.Outgoing[0].To != tc.peer || d.Incoming[0].To != tc.want.ID() || d.Outgoing[0].From != tc.want.ID() {
			t.Fatalf("wrong edges: %s", body)
		}
	}
}

func TestFederationResourceErrors(t *testing.T) {
	base, _, stop := seedAndServe(t, nil, api.WithClusterLister(stubLister{[]string{"prod"}}))
	defer stop()
	for _, path := range []string{"ns/Pod/p", "ns/Pod/p?cluster=", "ns/Pod/p?cluster=prod&cluster=prod", "ns/Pod/p?cluster=prod,other", "ns/Pod/p?cluster=prod%20", "ns/Pod/p?cluster=unknown", "other:ns/Pod/p?cluster=prod", "ns/Pod%2FSecret/p?cluster=prod", "ns/Pod/a%5Cb?cluster=prod", "ns/Pod/a%00?cluster=prod"} {
		resp, body := getWithToken(t, base+memberResources+path, "")
		if resp.StatusCode != 400 {
			t.Errorf("%s: %d %s", path, resp.StatusCode, body)
		}
	}
	resp, body := getWithToken(t, base+memberResources+"ns/Pod/p?cluster=prod", "")
	var failure api.ErrorResponse
	if resp.StatusCode != 404 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") || json.Unmarshal(body, &failure) != nil || failure.Code != "not_found" {
		t.Fatalf("missing resource: %d %s", resp.StatusCode, body)
	}
}

type countingMemberLister struct{ calls atomic.Int32 }

func (l *countingMemberLister) ListClusters() []string {
	l.calls.Add(1)
	return []string{"prod", "staging"}
}

func TestFederationResourceRBAC(t *testing.T) {
	l := new(countingMemberLister)
	base, _, stop := seedAndServe(t, nil, api.WithClusterLister(l), api.WithClusterRBAC(multicluster.NewRBACScope(rbacRule)))
	defer stop()
	before := l.calls.Load()
	for _, tc := range []struct {
		cluster, token string
		status         int
	}{{"prod", "", 401}, {"prod", "bad", 403}, {"staging", "tok-prod", 403}, {"unknown", "tok-prod", 403}} {
		resp, body := getWithToken(t, base+memberResources+"ns/Pod/p?cluster="+tc.cluster, tc.token)
		if resp.StatusCode != tc.status || l.calls.Load() != before {
			t.Fatalf("%s: %d %s; attachment calls=%d", tc.cluster, resp.StatusCode, body, l.calls.Load()-before)
		}
	}
	resp, _ := getWithToken(t, base+memberResources+"ns/Pod/p?cluster=prod", "tok-prod")
	if resp.StatusCode != 404 || l.calls.Load() == before {
		t.Fatal("authorized request did not reach member lookup")
	}
}

func TestFederationResourceOpenAPI(t *testing.T) {
	base, s, stop := seedAndServe(t, nil)
	defer stop()
	resp, _ := getWithToken(t, base+memberResources+"ns/Pod/p?cluster=prod", "")
	if resp.StatusCode != 503 {
		t.Fatalf("standalone: %d", resp.StatusCode)
	}
	path := memberResources + "{namespace}/{kind}/{name}"
	if _, ok := s.OpenAPISpecV1Alpha1()["paths"].(map[string]any)[path]; ok {
		t.Fatal("federation in alpha")
	}
	op := s.OpenAPISpecV1()["paths"].(map[string]any)[path].(map[string]any)["get"].(map[string]any)
	params := op["parameters"].([]map[string]any)
	if len(params) != 4 || params[3]["name"] != "cluster" || params[3]["required"] != true {
		t.Fatalf("params: %v", params)
	}
	success := op["responses"].(map[string]any)["200"]
	raw, _ := json.Marshal(success)
	if !strings.Contains(string(raw), `"#/components/schemas/ResourceDetailResponse"`) {
		t.Fatalf("schema: %s", raw)
	}
}
