// Copyright 2026 The KubeAtlas Authors
// SPDX-License-Identifier: Apache-2.0

package crd

import (
	"context"
	"testing"
	"time"

	"github.com/lithastra/kubeatlas/pkg/graph"
	"github.com/lithastra/kubeatlas/pkg/operations"
	"github.com/lithastra/kubeatlas/pkg/store/memory"
)

type ownershipBenchStore struct {
	graph.GraphStore
	lookups int64
	reads   int64
	writes  int64
	deletes int64
}

func (s *ownershipBenchStore) GetResource(ctx context.Context, id string) (graph.Resource, error) {
	s.lookups++
	return s.GraphStore.GetResource(ctx, id)
}

func (s *ownershipBenchStore) ListEdges(
	ctx context.Context,
	id string,
	dir graph.Direction,
) ([]graph.Edge, error) {
	s.reads++
	return s.GraphStore.ListEdges(ctx, id, dir)
}

func (s *ownershipBenchStore) UpsertEdge(
	ctx context.Context,
	e graph.Edge,
) error {
	s.writes++
	return s.GraphStore.UpsertEdge(ctx, e)
}

func (s *ownershipBenchStore) DeleteEdge(
	ctx context.Context,
	from, to string,
	typ graph.EdgeType,
) error {
	s.deletes++
	return s.GraphStore.DeleteEdge(ctx, from, to, typ)
}

func BenchmarkCRDOwnership(b *testing.B) {
	a := graph.OwnerRef{Kind: "ConfigMap", Name: "parent-a", UID: "uid-a"}
	c := graph.OwnerRef{Kind: "ConfigMap", Name: "parent-c", UID: "uid-c"}
	second := graph.OwnerRef{Kind: "ConfigMap", Name: "parent-b", UID: "uid-b"}

	cases := []struct {
		name   string
		first  []graph.OwnerRef
		next   []graph.OwnerRef
		change bool
	}{
		{
			name: "NoOwners",
		},
		{
			name:  "SingleOwner",
			first: []graph.OwnerRef{a},
		},
		{
			name:  "MultipleOwners",
			first: []graph.OwnerRef{a, second, c},
		},
		{
			name:   "OwnerReplacement",
			first:  []graph.OwnerRef{a},
			next:   []graph.OwnerRef{second},
			change: true,
		},
		{
			name:   "OwnerRemoval",
			first:  []graph.OwnerRef{a},
			next:   nil,
			change: true,
		},
	}

	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			ctx := context.Background()

			store := &ownershipBenchStore{
				GraphStore: memory.New(),
			}

			d := New(nil, store)

			tracker := operations.NewCoverageTracker(time.Minute)

			source, err := tracker.BeginSource(
				"",
				operations.CoverageSourceCRD,
				time.Now(),
			)
			if err != nil {
				b.Fatal(err)
			}

			token, err := source.BeginType(
				coverageFooGVR,
				time.Now(),
			)
			if err != nil {
				b.Fatal(err)
			}

			token.InitialDeliveryComplete(coverageFooGVR)
			token.WatchStarted(coverageFooGVR)

			r := graph.Resource{
				Kind:            "Foo",
				Namespace:       "default",
				Name:            "demo",
				UID:             "benchmark-uid",
				GroupVersion:    "example.com/v1",
				ResourceVersion: "1",
				OwnerReferences: tc.first,
			}

			if err := store.UpsertResource(ctx, r); err != nil {
				b.Fatal(err)
			}

			// Establish the initial graph outside the timed section.
			d.reconcileCRDEdges(ctx, coverageFooGVR, r, token)

			store.lookups = 0
			store.reads = 0
			store.writes = 0
			store.deletes = 0

			b.ReportAllocs()
			b.ResetTimer()

			for i := 0; i < b.N; i++ {
				if tc.change {
					if i%2 == 0 {
						r.OwnerReferences = tc.next
						r.ResourceVersion = "2"
					} else {
						r.OwnerReferences = tc.first
						r.ResourceVersion = "1"
					}
				}

				d.reconcileCRDEdges(
					ctx, coverageFooGVR, r, token,
				)
			}

			b.StopTimer()
			b.ReportMetric(float64(store.lookups)/float64(b.N), "owner-lookups/op")

			b.ReportMetric(
				float64(store.reads)/float64(b.N),
				"edge-reads/op",
			)
			b.ReportMetric(
				float64(store.writes)/float64(b.N),
				"edge-writes/op",
			)
			b.ReportMetric(
				float64(store.deletes)/float64(b.N),
				"edge-deletes/op",
			)
		})
	}
}
