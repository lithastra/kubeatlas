// Copyright 2026 The KubeAtlas Authors
// SPDX-License-Identifier: Apache-2.0

package crd

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/lithastra/kubeatlas/pkg/graph"
	"github.com/lithastra/kubeatlas/pkg/operations"
	"github.com/lithastra/kubeatlas/pkg/store/memory"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

type ownershipFailureStore struct {
	graph.GraphStore
	failure   string
	triggered bool
	cancel    context.CancelFunc
}

func (s *ownershipFailureStore) GetResource(ctx context.Context, id string) (graph.Resource, error) {
	if id == "/ConfigMap/parent-b" {
		switch s.failure {
		case "lookup":
			s.triggered = true
			return graph.Resource{}, errors.New("synthetic owner lookup failure")
		case "cancel-lookup":
			s.triggered = true
			s.cancel()
			return graph.Resource{}, ctx.Err()
		}
	}
	return s.GraphStore.GetResource(ctx, id)
}

func (s *ownershipFailureStore) ListEdges(
	ctx context.Context,
	id string,
	dir graph.Direction,
) ([]graph.Edge, error) {
	if s.failure == "cancel-list" {
		s.triggered = true
		s.cancel()
		return nil, ctx.Err()
	}
	if s.failure == "list" {
		s.triggered = true
		return nil, errors.New("synthetic ownership list failure")
	}
	return s.GraphStore.ListEdges(ctx, id, dir)
}

func (s *ownershipFailureStore) UpsertEdge(
	ctx context.Context,
	e graph.Edge,
) error {
	if s.failure == "cancel-upsert" {
		s.triggered = true
		s.cancel()
		return ctx.Err()
	}
	if s.failure == "upsert" {
		s.triggered = true
		return errors.New("synthetic ownership upsert failure")
	}
	return s.GraphStore.UpsertEdge(ctx, e)
}

func (s *ownershipFailureStore) DeleteEdge(
	ctx context.Context,
	from, to string,
	edgeType graph.EdgeType,
) error {
	if s.failure == "cancel-delete" {
		s.triggered = true
		s.cancel()
		return ctx.Err()
	}
	if s.failure == "delete" {
		s.triggered = true
		return errors.New("synthetic ownership delete failure")
	}
	return s.GraphStore.DeleteEdge(ctx, from, to, edgeType)
}

func TestCRDOwnershipFailureRecovery(t *testing.T) {
	for _, stage := range []string{
		"lookup",
		"cancel-lookup",
		"list",
		"upsert",
		"delete",
		"rego",
		"cancel",
		"cancel-list",
		"cancel-upsert",
		"cancel-delete",
	} {
		t.Run(stage, func(t *testing.T) {
			ctx := context.Background()
			base := memory.New()

			store := &ownershipFailureStore{
				GraphStore: base,
			}

			tracker := operations.NewCoverageTracker(time.Minute)
			token := newOwnershipCoverage(t, tracker, "")

			_, obj := coverageObjects(t)

			const childID = "default/Foo/demo"
			const parentA = "default/ConfigMap/parent-a"
			const parentB = "default/ConfigMap/parent-b"

			setOwner := func(name, version string) {
				obj.SetResourceVersion(version)
				obj.SetOwnerReferences([]metav1.OwnerReference{
					{
						APIVersion: "v1",
						Kind:       "ConfigMap",
						Name:       name,
						UID:        types.UID(name + "-uid"),
					},
				})
			}

			readOwners := func() []string {
				t.Helper()

				edges, err := base.ListEdges(
					ctx, childID, graph.DirectionOutgoing,
				)
				if err != nil {
					t.Fatal(err)
				}

				var owners []string
				for _, e := range edges {
					if e.Type == graph.EdgeTypeOwns {
						owners = append(owners, e.To)
					}
				}

				slices.Sort(owners)
				return owners
			}

			// Establish a known-good ownership relationship.
			d := New(nil, store)

			setOwner("parent-a", "1")
			d.handleUpsertEvent(
				ctx, coverageFooGVR, "Foo",
				obj, token, graph.EventTypeAdd,
			)

			if got := readOwners(); !slices.Equal(got, []string{parentA}) {
				t.Fatalf("initial ownership: got %v", got)
			}

			// Inject failure while changing the owner.
			setOwner("parent-b", "2")
			store.failure = stage

			updateCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			store.cancel = cancel

			if stage == "rego" || stage == "cancel" {
				rules := coverageRegoFunc(
					func(_ context.Context, _ graph.Resource) ([]graph.Edge, error) {
						store.triggered = true

						if stage == "cancel" {
							cancel()
							return nil, context.Canceled
						}

						return nil, errors.New("synthetic Rego failure")
					},
				)

				d = New(nil, store, WithRegoEvaluator(rules))
			}

			d.handleUpsertEvent(
				updateCtx, coverageFooGVR, "Foo",
				obj, token, graph.EventTypeUpdate,
			)

			if !store.triggered {
				t.Fatalf("%s failure was never exercised", stage)
			}

			if stage == "cancel" ||
				stage == "cancel-lookup" ||
				stage == "cancel-list" ||
				stage == "cancel-upsert" ||
				stage == "cancel-delete" {
				if !errors.Is(updateCtx.Err(), context.Canceled) {
					t.Fatalf("%s: expected cancelled context", stage)
				}

				row := coverageRow(
					memberCRDSource(t, tracker, ""),
					coverageFooGVR,
				)

				if slices.Contains(
					row.Reasons,
					operations.CoveragePersistenceFailed,
				) || slices.Contains(
					row.Reasons,
					operations.CoverageExtractionFailed,
				) {
					t.Fatalf(
						"%s: cancellation recorded as a failure: %v",
						stage, row.Reasons,
					)
				}
			}

			want := []string{parentA}
			if stage == "delete" || stage == "rego" ||
				stage == "cancel-delete" {
				want = []string{parentA, parentB}
			}

			if got := readOwners(); !slices.Equal(got, want) {
				t.Fatalf(
					"%s failure: expected %v, got %v",
					stage, want, got,
				)
			}

			// Retry the same resource version after recovery.
			store.failure = ""
			d = New(nil, store)

			d.handleUpsertEvent(
				ctx, coverageFooGVR, "Foo",
				obj, token, graph.EventTypeUpdate,
			)

			if got := readOwners(); !slices.Equal(got, []string{parentB}) {
				t.Fatalf(
					"%s recovery: expected only %s, got %v",
					stage, parentB, got,
				)
			}
		})
	}
}
