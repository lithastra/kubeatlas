// Copyright 2026 The KubeAtlas Authors
// SPDX-License-Identifier: Apache-2.0

package crd

import (
	"context"
	"testing"
	"time"

	"github.com/lithastra/kubeatlas/pkg/graph"
	"github.com/lithastra/kubeatlas/pkg/graph/analysis"
	"github.com/lithastra/kubeatlas/pkg/operations"
	"github.com/lithastra/kubeatlas/pkg/store/memory"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
)

func newOwnershipCoverage(
	t *testing.T,
	tracker *operations.CoverageTracker,
	cluster string,
) *operations.CoverageSession {
	t.Helper()

	source, err := tracker.BeginSource(
		cluster,
		operations.CoverageSourceCRD,
		time.Now(),
	)
	if err != nil {
		t.Fatal(err)
	}

	token, err := source.BeginType(coverageFooGVR, time.Now())
	if err != nil {
		t.Fatal(err)
	}

	token.InitialDeliveryComplete(coverageFooGVR)
	token.WatchStarted(coverageFooGVR)

	return token
}

func TestCRDOwnershipWithoutRego(t *testing.T) {
	ctx := context.Background()
	store := memory.New()

	tracker := operations.NewCoverageTracker(time.Minute)

	token := newOwnershipCoverage(t, tracker, "")

	owner := graph.Resource{
		Kind:            "ConfigMap",
		Name:            "parent",
		Namespace:       "default",
		UID:             "synthetic-parent-uid",
		GroupVersion:    "v1",
		ResourceVersion: "1",
	}

	if err := store.UpsertResource(ctx, owner); err != nil {
		t.Fatal(err)
	}

	_, obj := coverageObjects(t)

	obj.SetOwnerReferences([]metav1.OwnerReference{
		{
			APIVersion: "v1",
			Kind:       "ConfigMap",
			Name:       "parent",
			UID:        "synthetic-parent-uid",
		},
	})

	// Ownership discovery must work independently of Rego.
	d := New(nil, store)

	d.handleUpsert(ctx, coverageFooGVR, "Foo", obj, token)

	childID := "default/Foo/demo"

	child, err := store.GetResource(ctx, childID)
	if err != nil {
		t.Fatalf("custom resource was not stored: %v", err)
	}

	if len(child.OwnerReferences) != 1 {
		t.Fatalf(
			"expected one owner reference, got %+v",
			child.OwnerReferences,
		)
	}

	edges, err := store.ListEdges(
		ctx,
		childID,
		graph.DirectionOutgoing,
	)
	if err != nil {
		t.Fatal(err)
	}

	for _, edge := range edges {
		if edge.Type == graph.EdgeTypeOwns &&
			edge.From == childID &&
			edge.To == owner.ID() {
			return
		}
	}

	t.Fatalf(
		"missing OWNS edge from %s to %s; got %+v",
		childID,
		owner.ID(),
		edges,
	)
}

func TestCRDOwnershipClusterScopedParent(t *testing.T) {
	ctx := context.Background()
	store := memory.New()
	const member = "region-a"
	d := New(nil, store, WithClusterID(member))
	token := newOwnershipCoverage(t, operations.NewCoverageTracker(time.Minute), member)
	_, obj := coverageObjects(t)
	parent := graph.Resource{ClusterID: member, Kind: "Fleet", Name: "platform", UID: "fleet-uid", GroupVersion: "example.com/v1", ResourceVersion: "1"}
	obj.SetOwnerReferences([]metav1.OwnerReference{{
		APIVersion: parent.GroupVersion, Kind: parent.Kind, Name: parent.Name, UID: parent.UID,
	}})
	const childID = member + ":default/Foo/demo"
	observe := func(want string) {
		t.Helper()
		d.handleUpsert(ctx, coverageFooGVR, "Foo", obj, token)
		edges, err := store.ListEdges(ctx, childID, graph.DirectionOutgoing)
		if err != nil || len(edges) != 1 || edges[0].Type != graph.EdgeTypeOwns || edges[0].To != want {
			t.Fatalf("want one OWNS edge to %s, got %+v, err=%v", want, edges, err)
		}
	}

	// A matching UID in another member and a different UID in this member
	// are both insufficient evidence to change the reference's scope.
	other, replacement := parent, parent
	other.ClusterID = "region-b"
	replacement.UID = "another-uid"
	for _, r := range []graph.Resource{other, replacement} {
		if err := store.UpsertResource(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	observe(member + ":default/Fleet/platform")
	if err := store.UpsertResource(ctx, parent); err != nil {
		t.Fatal(err)
	}
	// The owner arrived after the child. Replay the same child version.
	observe(parent.ID())
	observe(parent.ID())
	for _, tc := range []struct {
		root, want string
		relation   analysis.ImpactRelation
	}{
		{parent.ID(), childID, analysis.ImpactDependents},
		{childID, parent.ID(), analysis.ImpactDependencies},
	} {
		result, err := analysis.AnalyzeStoredImpact(ctx, store, tc.root,
			analysis.ImpactOptions{ClusterID: member, Relation: tc.relation}, graph.ImpactSnapshotOptions{ClusterID: member})
		if err != nil {
			t.Fatal(err)
		}
		matches := result.Resources
		if len(matches) != 1 || matches[0].Resource.ID != tc.want || len(matches[0].Path) != 1 || matches[0].Path[0].OwnerUIDStatus != "matched" {
			t.Fatalf("%s: expected one UID-verified path to %s, got %+v", tc.relation, tc.want, matches)
		}
	}
}

func TestCRDOwnershipApplicationSet(t *testing.T) {
	ctx := context.Background()
	store := memory.New()
	d := New(nil, store)
	gvr := schema.GroupVersionResource{Group: "argoproj.io", Version: "v1alpha1", Resource: "applications"}
	app := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "argoproj.io/v1alpha1", "kind": "Application",
		"metadata": map[string]any{"namespace": "gitops", "name": "api", "uid": "app-uid", "resourceVersion": "1"},
		"spec":     map[string]any{"project": "platform"},
	}}
	app.SetOwnerReferences([]metav1.OwnerReference{{
		APIVersion: app.GetAPIVersion(), Kind: "ApplicationSet", Name: "services", UID: "set-uid",
	}})
	d.handleUpsert(ctx, gvr, app.GetKind(), app, nil)
	const id = "gitops/Application/api"
	edges, err := store.ListEdges(ctx, id, graph.DirectionOutgoing)
	if err != nil || len(edges) != 1 || edges[0].Type != graph.EdgeTypeOwns || edges[0].To != "gitops/ApplicationSet/services" {
		t.Fatalf("expected only the ApplicationSet owner, got %+v, err=%v", edges, err)
	}
	// The project reference remains but is not Kubernetes ownership.
	app.SetOwnerReferences(nil)
	app.SetResourceVersion("2")
	d.handleUpsertEvent(ctx, gvr, app.GetKind(), app, nil, graph.EventTypeUpdate)
	if edges, err := store.ListEdges(ctx, id, graph.DirectionOutgoing); err != nil || len(edges) != 0 {
		t.Fatalf("unexpected ownership after removing reference: %+v, err=%v", edges, err)
	}
}

func TestCRDOwnershipWithRego(t *testing.T) {
	ctx := context.Background()
	store := memory.New()

	tracker := operations.NewCoverageTracker(time.Minute)
	token := newOwnershipCoverage(t, tracker, "")

	_, obj := coverageObjects(t)

	obj.SetOwnerReferences([]metav1.OwnerReference{
		{
			APIVersion: "v1",
			Kind:       "ConfigMap",
			Name:       "parent",
			UID:        "synthetic-parent-uid",
		},
	})

	d := New(nil, store, WithRegoEvaluator(memberRules{}))

	d.handleUpsert(ctx, coverageFooGVR, "Foo", obj, token)

	childID := "default/Foo/demo"

	edges, err := store.ListEdges(ctx, childID, graph.DirectionOutgoing)
	if err != nil {
		t.Fatal(err)
	}

	if len(edges) != 2 {
		t.Fatalf("expected two outgoing edges, got %+v", edges)
	}

	var hasOwnership, hasRego bool

	for _, edge := range edges {
		if edge.Type == graph.EdgeTypeOwns &&
			edge.To == "default/ConfigMap/parent" {
			hasOwnership = true
		}

		if edge.Type == graph.EdgeTypeUsesConfigMap &&
			edge.To == "default/Bar/target" {
			hasRego = true
		}
	}

	if !hasOwnership || !hasRego {
		t.Fatalf("expected ownership and Rego edges, got %+v", edges)
	}
}

func TestCRDOwnershipLifecycle(t *testing.T) {
	ctx := context.Background()
	store := memory.New()

	tracker := operations.NewCoverageTracker(time.Minute)
	token := newOwnershipCoverage(t, tracker, "")

	parentA := metav1.OwnerReference{
		APIVersion: "v1",
		Kind:       "ConfigMap",
		Name:       "parent-a",
		UID:        "parent-a-uid",
	}

	parentB := metav1.OwnerReference{
		APIVersion: "v1",
		Kind:       "ConfigMap",
		Name:       "parent-b",
		UID:        "parent-b-uid",
	}

	for _, parent := range []metav1.OwnerReference{parentA, parentB} {
		err := store.UpsertResource(ctx, graph.Resource{
			Kind:            parent.Kind,
			Name:            parent.Name,
			Namespace:       "default",
			UID:             parent.UID,
			GroupVersion:    parent.APIVersion,
			ResourceVersion: "1",
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	_, obj := coverageObjects(t)
	d := New(nil, store, WithRegoEvaluator(memberRules{}))

	const childID = "default/Foo/demo"

	steps := []struct {
		name    string
		version string
		owners  []metav1.OwnerReference
		want    string
	}{
		{
			name:    "initial owner",
			version: "1",
			owners:  []metav1.OwnerReference{parentA},
			want:    "default/ConfigMap/parent-a",
		},
		{
			name:    "unchanged replay",
			version: "1",
			owners:  []metav1.OwnerReference{parentA},
			want:    "default/ConfigMap/parent-a",
		},
		{
			name:    "owner changed",
			version: "2",
			owners:  []metav1.OwnerReference{parentB},
			want:    "default/ConfigMap/parent-b",
		},
		{
			name:    "owner removed",
			version: "3",
			owners:  nil,
			want:    "",
		},
	}

	for i, step := range steps {
		obj.SetResourceVersion(step.version)
		obj.SetOwnerReferences(step.owners)

		event := graph.EventTypeUpdate
		if i == 0 {
			event = graph.EventTypeAdd
		}

		d.handleUpsertEvent(ctx, coverageFooGVR, "Foo", obj, token, event)

		edges, err := store.ListEdges(ctx, childID, graph.DirectionOutgoing)
		if err != nil {
			t.Fatal(err)
		}

		var owners []string
		hasRego := false

		for _, edge := range edges {
			if edge.Type == graph.EdgeTypeOwns {
				owners = append(owners, edge.To)
			}

			if edge.Type == graph.EdgeTypeUsesConfigMap &&
				edge.To == "default/Bar/target" {
				hasRego = true
			}
		}

		if !hasRego {
			t.Errorf("%s: Rego relationship was lost", step.name)
		}

		if step.want == "" {
			if len(owners) != 0 {
				t.Errorf("%s: expected no owners, got %v",
					step.name, owners)
			}
		} else if len(owners) != 1 || owners[0] != step.want {
			t.Errorf("%s: expected owner %s, got %v",
				step.name, step.want, owners)
		}
	}
}

func TestCRDOwnershipMultiClusterIsolation(t *testing.T) {
	ctx := context.Background()
	store := memory.New()
	tracker := operations.NewCoverageTracker(time.Minute)

	newMember := func(cluster string) func(string, string) {
		t.Helper()

		token := newOwnershipCoverage(t, tracker, cluster)

		d := New(nil, store, WithClusterID(cluster))

		_, obj := coverageObjects(t)

		return func(version, parent string) {
			t.Helper()

			obj.SetResourceVersion(version)

			if parent == "" {
				obj.SetOwnerReferences(nil)
			} else {
				ref := metav1.OwnerReference{
					APIVersion: "v1",
					Kind:       "ConfigMap",
					Name:       parent,
					UID:        obj.GetUID() + "-owner-" + types.UID(parent),
				}

				err := store.UpsertResource(ctx, graph.Resource{
					ClusterID:       cluster,
					Kind:            ref.Kind,
					Namespace:       "default",
					Name:            ref.Name,
					UID:             ref.UID,
					GroupVersion:    ref.APIVersion,
					ResourceVersion: "1",
				})
				if err != nil {
					t.Fatal(err)
				}

				obj.SetOwnerReferences([]metav1.OwnerReference{ref})
			}

			event := graph.EventTypeUpdate
			if version == "1" {
				event = graph.EventTypeAdd
			}

			d.handleUpsertEvent(
				ctx,
				coverageFooGVR,
				"Foo",
				obj,
				token,
				event,
			)
		}
	}

	assertOwner := func(cluster, expected string) {
		t.Helper()

		childID := cluster + ":default/Foo/demo"

		child, err := store.GetResource(ctx, childID)
		if err != nil {
			t.Fatalf("%s: missing child: %v", cluster, err)
		}

		if child.ClusterID != cluster {
			t.Fatalf("%s: incorrect cluster identity: %q",
				cluster, child.ClusterID)
		}

		edges, err := store.ListEdges(
			ctx,
			childID,
			graph.DirectionOutgoing,
		)
		if err != nil {
			t.Fatal(err)
		}

		var owners []string

		for _, edge := range edges {
			if edge.Type != graph.EdgeTypeOwns {
				continue
			}

			if edge.From != childID {
				t.Fatalf("%s: unexpected source: %s",
					cluster, edge.From)
			}

			owners = append(owners, edge.To)
		}

		if expected == "" {
			if len(owners) != 0 {
				t.Fatalf("%s: expected no owners, got %v",
					cluster, owners)
			}
			return
		}

		want := cluster + ":default/ConfigMap/" + expected

		if len(owners) != 1 || owners[0] != want {
			t.Fatalf("%s: expected owner %s, got %v",
				cluster, want, owners)
		}
	}

	central := newMember("central")
	edge := newMember("edge")

	// Identically named resources must remain independent.
	central("1", "parent-a")
	edge("1", "parent-a")

	assertOwner("central", "parent-a")
	assertOwner("edge", "parent-a")

	// Replacing Central's owner must leave Edge unchanged.
	central("2", "parent-b")

	assertOwner("central", "parent-b")
	assertOwner("edge", "parent-a")

	// Removing Central's owner must leave Edge unchanged.
	central("3", "")

	assertOwner("central", "")
	assertOwner("edge", "parent-a")

	// Edge independently removes its owner.
	edge("2", "")

	assertOwner("central", "")
	assertOwner("edge", "")
}

func TestCRDOwnershipPreservesRegoEdges(t *testing.T) {
	tests := []struct {
		name       string
		regoTarget string
		wantCount  int
	}{
		{
			name:       "independent ownership",
			regoTarget: "default/Bar/target",
			wantCount:  2,
		},
		{
			name:       "overlapping ownership",
			regoTarget: "default/ConfigMap/parent",
			wantCount:  1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			store := memory.New()

			tracker := operations.NewCoverageTracker(time.Minute)
			token := newOwnershipCoverage(t, tracker, "")

			rules := coverageRegoFunc(
				func(_ context.Context, r graph.Resource) ([]graph.Edge, error) {
					return []graph.Edge{
						{
							From: r.ID(),
							To:   tc.regoTarget,
							Type: graph.EdgeTypeOwns,
							Attributes: map[string]string{
								"test-source": "rego",
							},
						},
					}, nil
				},
			)

			d := New(nil, store, WithRegoEvaluator(rules))

			_, obj := coverageObjects(t)
			obj.SetResourceVersion("1")

			obj.SetOwnerReferences([]metav1.OwnerReference{
				{
					APIVersion: "v1",
					Kind:       "ConfigMap",
					Name:       "parent",
					UID:        "parent-uid",
				},
			})

			const childID = "default/Foo/demo"
			const metadataTarget = "default/ConfigMap/parent"

			assertOwnership := func(wantCount int, wantMetadata bool) {
				t.Helper()

				edges, err := store.ListEdges(
					ctx,
					childID,
					graph.DirectionOutgoing,
				)
				if err != nil {
					t.Fatal(err)
				}

				if len(edges) != wantCount {
					t.Fatalf(
						"expected %d edges, got %+v",
						wantCount, edges,
					)
				}

				var foundRego, foundMetadata bool

				for _, edge := range edges {
					if edge.From != childID ||
						edge.Type != graph.EdgeTypeOwns {
						t.Fatalf("unexpected edge: %+v", edge)
					}

					if edge.To == tc.regoTarget &&
						edge.Attributes["test-source"] == "rego" {
						foundRego = true
					}

					if edge.To == metadataTarget &&
						edge.Attributes["kubeatlas.io/owner-reference"] == "true" {
						foundMetadata = true
					}
				}

				if !foundRego {
					t.Fatalf("Rego ownership missing: %+v", edges)
				}

				if foundMetadata != wantMetadata {
					t.Fatalf(
						"metadata ownership: want %v, got %v; edges %+v",
						wantMetadata, foundMetadata, edges,
					)
				}
			}

			// Both extraction sources are active.
			d.handleUpsertEvent(
				ctx, coverageFooGVR, "Foo",
				obj, token, graph.EventTypeAdd,
			)

			assertOwnership(tc.wantCount, tc.regoTarget != metadataTarget)

			// Replaying the same object must preserve ownership.
			d.handleUpsertEvent(
				ctx, coverageFooGVR, "Foo",
				obj, token, graph.EventTypeUpdate,
			)

			assertOwnership(tc.wantCount, tc.regoTarget != metadataTarget)

			// Remove Kubernetes ownership without re-emitting
			// the Rego edge. Cleanup must preserve the stored
			// relationship belonging to the other source.
			obj.SetResourceVersion("2")
			obj.SetOwnerReferences(nil)

			metadataOnly := New(nil, store)

			metadataOnly.handleUpsertEvent(
				ctx, coverageFooGVR, "Foo",
				obj, token, graph.EventTypeUpdate,
			)

			assertOwnership(1, false)
		})
	}
}

func TestCRDOwnershipMultipleOwners(t *testing.T) {
	ctx := context.Background()
	store := memory.New()
	tracker := operations.NewCoverageTracker(time.Minute)
	token := newOwnershipCoverage(t, tracker, "")

	d := New(nil, store)

	_, obj := coverageObjects(t)

	const childID = "default/Foo/demo"

	steps := []struct {
		name    string
		version string
		owners  []string
	}{
		{"initial owners", "1", []string{"a", "b"}},
		{"reordered owners", "2", []string{"b", "a"}},
		{"remove one owner", "3", []string{"b"}},
		{"add another owner", "4", []string{"b", "c"}},
		{"replace all owners", "5", []string{"a"}},
		{"remove all owners", "6", nil},
	}

	for i, step := range steps {
		var refs []metav1.OwnerReference
		want := make(map[string]bool)

		for _, name := range step.owners {
			parent := "parent-" + name

			refs = append(refs, metav1.OwnerReference{
				APIVersion: "v1",
				Kind:       "ConfigMap",
				Name:       parent,
				UID:        types.UID(parent + "-uid"),
			})

			want["default/ConfigMap/"+parent] = true
		}

		obj.SetResourceVersion(step.version)
		obj.SetOwnerReferences(refs)

		event := graph.EventTypeUpdate
		if i == 0 {
			event = graph.EventTypeAdd
		}

		d.handleUpsertEvent(
			ctx, coverageFooGVR, "Foo",
			obj, token, event,
		)

		edges, err := store.ListEdges(
			ctx, childID, graph.DirectionOutgoing,
		)
		if err != nil {
			t.Fatal(err)
		}

		if len(edges) != len(want) {
			t.Fatalf("%s: expected %d edges, got %+v",
				step.name, len(want), edges)
		}

		for _, edge := range edges {
			if edge.Type != graph.EdgeTypeOwns ||
				edge.From != childID ||
				!want[edge.To] {
				t.Fatalf("%s: unexpected edge %+v",
					step.name, edge)
			}

			delete(want, edge.To)
		}

		if len(want) != 0 {
			t.Fatalf("%s: missing owners %v",
				step.name, want)
		}
	}
}

func TestCRDOwnershipReservedMarker(t *testing.T) {
	ctx := context.Background()
	store := memory.New()
	tracker := operations.NewCoverageTracker(time.Minute)
	token := newOwnershipCoverage(t, tracker, "")

	const (
		marker   = "kubeatlas.io/owner-reference"
		childID  = "default/Foo/demo"
		targetID = "default/ConfigMap/rego-parent"
	)

	attrs := map[string]string{
		marker:   "true",
		"source": "rego",
	}

	rules := coverageRegoFunc(func(
		_ context.Context,
		r graph.Resource,
	) ([]graph.Edge, error) {
		return []graph.Edge{{
			From:       r.ID(),
			To:         targetID,
			Type:       graph.EdgeTypeOwns,
			Attributes: attrs,
		}}, nil
	})

	_, obj := coverageObjects(t)
	obj.SetOwnerReferences(nil)
	obj.SetResourceVersion("1")

	d := New(nil, store, WithRegoEvaluator(rules))
	d.handleUpsert(ctx, coverageFooGVR, "Foo", obj, token)

	assertPreserved := func() {
		t.Helper()

		edges, err := store.ListEdges(
			ctx, childID, graph.DirectionOutgoing,
		)
		if err != nil {
			t.Fatal(err)
		}

		if len(edges) != 1 {
			t.Fatalf("expected one Rego edge, got %+v", edges)
		}

		edge := edges[0]

		if edge.From != childID ||
			edge.To != targetID ||
			edge.Type != graph.EdgeTypeOwns {
			t.Fatalf("unexpected Rego edge: %+v", edge)
		}

		if _, exists := edge.Attributes[marker]; exists {
			t.Fatal("Rego edge retained reserved ownership marker")
		}

		if edge.Attributes["source"] != "rego" {
			t.Fatal("ordinary Rego attributes were lost")
		}
	}

	assertPreserved()

	// Evaluator-owned attributes may be shared or cached.
	if attrs[marker] != "true" || attrs["source"] != "rego" {
		t.Fatal("reconciliation mutated evaluator-owned attributes")
	}

	// A subsequent metadata-only reconciliation must preserve
	// ownership emitted independently by the evaluator.
	obj.SetResourceVersion("2")

	withoutRego := New(nil, store)

	withoutRego.handleUpsertEvent(
		ctx,
		coverageFooGVR,
		"Foo",
		obj,
		token,
		graph.EventTypeUpdate,
	)

	assertPreserved()
}
