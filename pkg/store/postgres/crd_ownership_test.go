// Copyright 2026 The KubeAtlas Authors
// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"testing"

	"github.com/lithastra/kubeatlas/pkg/graph"
)

func TestCRDOwnershipReachabilityAndImpact(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping testcontainers test in short mode")
	}

	h := StartPostgresWithAGE(t)
	ctx := context.Background()

	s, err := New(ctx, Config{DSN: h.ConnStr})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)

	parent := graph.Resource{
		Kind:            "ConfigMap",
		Name:            "parent",
		Namespace:       "demo",
		UID:             "parent-uid",
		GroupVersion:    "v1",
		ResourceVersion: "1",
	}

	child := graph.Resource{
		Kind:            "Foo",
		Name:            "child",
		Namespace:       "demo",
		UID:             "child-uid",
		GroupVersion:    "example.com/v1",
		ResourceVersion: "1",
	}

	for _, r := range []graph.Resource{parent, child} {
		if err := s.UpsertResource(ctx, r); err != nil {
			t.Fatal(err)
		}
	}

	edge := graph.Edge{
		From: child.ID(),
		To:   parent.ID(),
		Type: graph.EdgeTypeOwns,
		Attributes: map[string]string{
			"kubeatlas.io/owner-reference": "true",
		},
	}

	if err := s.UpsertEdge(ctx, edge); err != nil {
		t.Fatal(err)
	}

	edges, err := s.ListEdges(
		ctx, child.ID(), graph.DirectionOutgoing,
	)
	if err != nil {
		t.Fatal(err)
	}

	if len(edges) != 1 ||
		edges[0].From != child.ID() ||
		edges[0].To != parent.ID() ||
		edges[0].Type != graph.EdgeTypeOwns {
		t.Fatalf("unexpected PostgreSQL edges: %+v", edges)
	}

	t.Log("PASS: ownership persisted in PostgreSQL")

	// A parent must expose its dependent custom resource.
	incoming, err := s.ListReachable(
		ctx,
		parent.ID(),
		graph.TraverseOptions{
			Direction: graph.DirectionIncoming,
			MaxDepth:  5,
		},
	)
	if err != nil {
		t.Fatal(err)
	}

	foundChild := false
	for _, r := range incoming {
		if r.ID() == child.ID() {
			foundChild = true
		}
	}

	if !foundChild {
		t.Fatalf("child missing from incoming traversal: %+v", incoming)
	}

	t.Log("PASS: parent reaches dependent custom resource")

	// The custom resource must expose its owner.
	outgoing, err := s.ListReachable(
		ctx,
		child.ID(),
		graph.TraverseOptions{
			Direction: graph.DirectionOutgoing,
			MaxDepth:  5,
		},
	)
	if err != nil {
		t.Fatal(err)
	}

	foundParent := false
	for _, r := range outgoing {
		if r.ID() == parent.ID() {
			foundParent = true
		}
	}

	if !foundParent {
		t.Fatalf("parent missing from outgoing traversal: %+v", outgoing)
	}

	t.Log("PASS: custom resource reaches parent")

	projection, err := s.SnapshotImpact(
		ctx,
		graph.ImpactSnapshotOptions{},
	)
	if err != nil {
		t.Fatal(err)
	}

	resources := make(map[string]bool)

	for _, r := range projection.Resources {
		resources[r.ID()] = true
	}

	if !resources[parent.ID()] || !resources[child.ID()] {
		t.Fatalf("impact projection missing resources: %+v", resources)
	}

	t.Log("PASS: impact projection contains both resources")

	foundOwnership := false

	for _, e := range projection.Edges {
		if e.From == child.ID() &&
			e.To == parent.ID() &&
			e.Type == graph.EdgeTypeOwns {
			foundOwnership = true
		}
	}

	if !foundOwnership {
		t.Fatalf("impact projection missing ownership: %+v",
			projection.Edges)
	}

	t.Log("PASS: impact projection contains CRD ownership")
}
