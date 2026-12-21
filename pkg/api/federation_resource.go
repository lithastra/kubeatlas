// Copyright 2026 The KubeAtlas Authors
// SPDX-License-Identifier: Apache-2.0

package api

import (
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/lithastra/kubeatlas/pkg/graph"
)

const federationResourcePath = "/api/v1/federation/resources/{namespace}/{kind}/{name}"

func (s *Server) handleFederationResource(w http.ResponseWriter, r *http.Request) {
	allow, status := s.clusterVisibility(r)
	if status == http.StatusUnauthorized {
		writeError(w, status, "unauthorized", "a bearer token is required for cluster access")
		return
	}
	if status != 0 {
		writeError(w, http.StatusForbidden, "forbidden", "not authorized for the requested cluster")
		return
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	cluster := query.Get("cluster")
	if err != nil || len(query["cluster"]) != 1 || !validImpactSegment(cluster, false) || strings.Contains(cluster, ",") {
		writeError(w, http.StatusBadRequest, CodeInvalidArgument, "select exactly one cluster")
		return
	}
	if _, ok := allow[cluster]; allow != nil && !ok {
		writeError(w, http.StatusForbidden, "forbidden", "not authorized for the requested cluster")
		return
	}
	ns, kind, name, ok := pathParts(r)
	if !ok || !validImpactSegment(r.PathValue("namespace"), false) || !validImpactSegment(kind, false) || !validImpactSegment(name, true) {
		writeError(w, http.StatusBadRequest, CodeInvalidArgument, "invalid resource path")
		return
	}
	if s.clusterLister == nil {
		writeError(w, http.StatusServiceUnavailable, CodeUnavailable, "federation is not enabled")
		return
	}
	if !slices.Contains(s.clusterLister.ListClusters(), cluster) {
		writeError(w, http.StatusBadRequest, CodeInvalidArgument, "cluster is not attached")
		return
	}

	ctx := r.Context()
	id := graph.Resource{ClusterID: cluster, Namespace: ns, Kind: kind, Name: name}.ID()
	res, err := s.store.GetResource(ctx, id)
	if err != nil {
		writeNotFoundOr500(w, err, id)
		return
	}
	if res.ClusterID != cluster || res.ID() != id {
		writeError(w, http.StatusNotFound, CodeNotFound, "resource not found")
		return
	}
	incoming, err := s.store.ListEdges(ctx, id, graph.DirectionIncoming)
	if err != nil {
		writeError(w, http.StatusInternalServerError, CodeInternal, "cannot read incoming edges")
		return
	}
	outgoing, err := s.store.ListEdges(ctx, id, graph.DirectionOutgoing)
	if err != nil {
		writeError(w, http.StatusInternalServerError, CodeInternal, "cannot read outgoing edges")
		return
	}
	writeJSON(w, http.StatusOK, ResourceDetailResponse{
		Resource: res,
		Incoming: memberEdges(incoming, cluster),
		Outgoing: memberEdges(outgoing, cluster),
	})
}

func memberEdges(edges []graph.Edge, cluster string) []graph.Edge {
	out := make([]graph.Edge, 0, len(edges))
	for _, edge := range edges {
		if graph.ImpactIDInCluster(edge.From, cluster) && graph.ImpactIDInCluster(edge.To, cluster) {
			out = append(out, edge)
		}
	}
	return out
}
