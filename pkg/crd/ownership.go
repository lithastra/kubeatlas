// Copyright 2026 The KubeAtlas Authors
// SPDX-License-Identifier: Apache-2.0

package crd

import (
	"context"
	"errors"
	"time"

	"github.com/lithastra/kubeatlas/pkg/discovery"
	"github.com/lithastra/kubeatlas/pkg/extractor"
	"github.com/lithastra/kubeatlas/pkg/graph"
	"github.com/lithastra/kubeatlas/pkg/operations"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// reconcileCRDEdges derives Kubernetes ownership and optional Rego
// relationships for a stored custom resource.
//
// Only ownership edges managed by metadata extraction are eligible
// for removal. Incomplete extraction or persistence prevents pruning.
// The caller retains the member repair lock when configured.
func (d *Discovery) reconcileCRDEdges(
	ctx context.Context,
	gvr schema.GroupVersionResource,
	r graph.Resource,
	coverage *operations.CoverageSession,
) {
	// Kubernetes owner references are independent of operator-specific
	// rule packs. Derive ownership edges even when Rego is disabled.
	edges, err := (extractor.OwnsExtractor{}).Extract(ctx, r, nil)

	canPrune := err == nil && graph.ValidResourceVersion(r)
	if err != nil {
		coverage.RecordGap(gvr, operations.CoverageExtractionFailed, time.Now())
		d.logger.Warn("ownership extraction failed",
			"id", r.ID(), "err", err)
	}

	// OwnsExtractor emits one edge per reference in metadata order. A
	// namespaced child may instead reference a cluster-scoped owner. Only
	// an exact UID match in this member overrides the normal namespace.
	owners := edges[:0]
	for i, edge := range edges {
		ref := r.OwnerReferences[i]
		if r.Namespace != "" && ref.UID != "" {
			id := graph.Resource{ClusterID: r.ClusterID, Kind: ref.Kind, Name: ref.Name}.ID()
			owner, lookupErr := d.store.GetResource(ctx, id)
			if ctx.Err() != nil {
				return
			}
			var missing graph.ErrNotFound
			switch {
			case lookupErr == nil && owner.UID == ref.UID && owner.ID() == id:
				edge.To = id
			case lookupErr != nil && !errors.As(lookupErr, &missing):
				coverage.RecordGap(gvr, operations.CoveragePersistenceFailed, time.Now())
				d.logger.Warn("resolve CRD owner scope failed", "id", id, "err", lookupErr)
				canPrune = false
				continue
			}
		}
		owners = append(owners, edge)
	}
	edges = owners
	ownerCount := len(edges)

	if d.rego != nil {
		regoEdges, err := d.rego.EvaluateForResource(ctx, r)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			coverage.RecordGap(gvr, operations.CoverageExtractionFailed, time.Now())
			canPrune = false
			d.logger.Warn("rego eval failed; retaining usable completed module edges",
				"id", r.ID(), "err", err)
		}
		edges = append(edges, regoEdges...)
	}

	// An active extraction failure does not bypass the whole-batch scope guard.
	edges, scopeErr := discovery.ScopeCollectorEdges(edges, d.clusterID)
	if scopeErr != nil {
		coverage.RecordGap(gvr, operations.CoverageExtractionFailed, time.Now())
		d.logger.Warn("CRD edge scope rejected", "id", r.ID(), "err", scopeErr)
		return
	}

	// Only reconcile ownership derived from Kubernetes ownerReferences.
	// Rego rules may independently emit OWNS edges.
	const ownerReferenceAttribute = "kubeatlas.io/owner-reference"

	if ctx.Err() != nil {
		return
	}

	current, listErr := d.store.ListEdges(
		ctx, r.ID(), graph.DirectionOutgoing,
	)
	if listErr != nil {
		if ctx.Err() != nil {
			return
		}
		coverage.RecordGap(gvr, operations.CoveragePersistenceFailed, time.Now())
		d.logger.Warn("list CRD ownership edges failed",
			"id", r.ID(), "err", listErr)
		canPrune = false
	}

	stale := make(map[string]graph.Edge)
	unmanaged := make(map[string]bool)

	for _, e := range current {
		if e.Type != graph.EdgeTypeOwns || e.From != r.ID() {
			continue
		}
		if e.Attributes[ownerReferenceAttribute] == "true" {
			stale[e.To] = e
		} else {
			unmanaged[e.To] = true
		}
	}

	// Preserve Rego ownership when both sources emit the same edge.
	for _, e := range edges[ownerCount:] {
		if e.Type == graph.EdgeTypeOwns && e.From == r.ID() {
			unmanaged[e.To] = true
		}
	}

	for i, e := range edges {
		if ctx.Err() != nil {
			return
		}

		if e.Type == graph.EdgeTypeOwns && e.From == r.ID() {
			delete(stale, e.To)

			if i < ownerCount {
				if listErr != nil || unmanaged[e.To] {
					continue
				}
				attrs := make(map[string]string, len(e.Attributes)+1)
				for k, v := range e.Attributes {
					attrs[k] = v
				}
				attrs[ownerReferenceAttribute] = "true"
				e.Attributes = attrs
			} else if _, exists := e.Attributes[ownerReferenceAttribute]; exists {
				// Reserve the ownership marker for metadata extraction.
				attrs := make(map[string]string, len(e.Attributes))
				for k, v := range e.Attributes {
					if k != ownerReferenceAttribute {
						attrs[k] = v
					}
				}
				e.Attributes = attrs
			}
		}

		if err := d.store.UpsertEdge(ctx, e); err != nil {
			if ctx.Err() != nil {
				return
			}
			canPrune = false
			coverage.RecordGap(gvr, operations.CoveragePersistenceFailed, time.Now())
			d.logger.Warn("upsert CRD edge failed",
				"from", e.From, "to", e.To, "type", e.Type, "err", err)
		}
	}

	// Incomplete extraction or persistence is insufficient evidence
	// that an existing ownership relationship has disappeared.
	if !canPrune || ctx.Err() != nil {
		return
	}

	for _, e := range stale {
		if ctx.Err() != nil {
			return
		}
		if err := d.store.DeleteEdge(ctx, e.From, e.To, e.Type); err != nil {
			if ctx.Err() != nil {
				return
			}
			coverage.RecordGap(gvr, operations.CoveragePersistenceFailed, time.Now())
			d.logger.Warn("delete stale CRD ownership edge failed",
				"from", e.From, "to", e.To, "err", err)
		}
	}
}
