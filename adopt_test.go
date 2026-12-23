// Copyright 2026 High Five Labs
// SPDX-License-Identifier: Apache-2.0

package extensions

import (
	"context"
	"testing"

	"github.com/highfivelabs/krm-rest-runtime/reconciler"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// The README's upgrade step for a ClientCertificate made when that kind
// called /certificates: an OriginCaCertificate with adopt-id takes the
// certificate over. It issues no new one, and its deletion revokes that one.
func TestOriginCaCertificateTakesOverByID(t *testing.T) {
	h := newHarness(t, "OriginCaCertificate")
	first := h.object("first")
	if err := unstructured.SetNestedField(first.Object, int64(365), "spec", "requested_validity"); err != nil {
		t.Fatal(err)
	}
	h.create(first)
	made := h.sync("first")
	h.sync("first") // the validity it asked for is no drift
	if made == "" || len(h.writes) != 1 {
		t.Fatalf("made %q with %v", made, h.writes)
	}

	// What the README says to leave out: no read answers either, so nothing
	// could show that they are the same.
	next := h.object("next")
	unstructured.RemoveNestedField(next.Object, "spec", "csr")
	unstructured.RemoveNestedField(next.Object, "spec", "requested_validity")
	next.SetAnnotations(map[string]string{reconciler.AnnAdoptID: made})
	h.valid(next)
	h.create(next)
	for range 2 {
		if id := h.sync("next"); id != made {
			t.Fatalf("took over %q, want %q", id, made)
		}
	}
	if len(h.writes) != 1 {
		t.Fatalf("taking it over wrote %v", h.writes[1:])
	}
	if err := h.client.Delete(context.Background(), h.get("next")); err != nil {
		t.Fatal(err)
	}
	h.reconcile("next")
	if len(h.writes) != 2 || h.writes[1] != "DELETE /certificates/"+made {
		t.Fatalf("deleting it wrote %v", h.writes[1:])
	}
}
