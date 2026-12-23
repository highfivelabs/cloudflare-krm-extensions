// Copyright 2026 High Five Labs
// SPDX-License-Identifier: Apache-2.0

package extensions

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"testing"
)

// Kinds whose create answers its ID somewhere other than id, tested with that
// answer: the fake alone would put an id there, and hide an object that never
// finds its resource and makes another at every retry.
func TestIDFromTheCreatesAnswer(t *testing.T) {
	// The fake keeps the ID where the descriptor looks for it, in every answer.
	// Cloudflare puts the whole resource there in a create's, and nothing in a
	// read's.
	inside := func(field string) func(string, map[string]any) {
		return func(method string, result map[string]any) { reshape(method, field, result) }
	}
	noID := func(_ string, result map[string]any) { delete(result, "id") }
	for kind, answer := range map[string]func(string, map[string]any){
		"ZeroTrustDlpDataset":    inside("dataset"),
		"ApiShieldSchema":        inside("schema"),
		"VectorizeIndex":         noID,
		"CustomPageAsset":        noID,
		"AccountCustomPageAsset": noID,
	} {
		t.Run(kind, func(t *testing.T) {
			h := newHarness(t, kind)
			h.answer = answer
			h.create(h.object("one"))
			id := h.sync("one")
			if again := h.sync("one"); id == "" || again != id {
				t.Errorf("ID %q, then %q", id, again)
			}
			if len(h.writes) != 1 {
				t.Errorf("wrote %v", h.writes)
			}
		})
	}
}

func reshape(method, field string, result map[string]any) {
	made, _ := result[field].(map[string]any)
	delete(result, field)
	maps.Copy(result, made)
	if method == http.MethodPost {
		whole := maps.Clone(result)
		clear(result)
		result[field] = whole
	}
}

// A dataset's create answers its secret as text, in the field where a read
// answers whether it has one.
func TestDatasetSecretStaysOutOfStatus(t *testing.T) {
	h := newHarness(t, "ZeroTrustDlpDataset")
	h.answer = func(method string, result map[string]any) {
		reshape(method, "dataset", result)
		if method == http.MethodPost {
			result["secret"] = "s3cret-value"
		}
	}
	h.create(h.object("cards"))
	for range 2 {
		h.sync("cards")
		if st := fmt.Sprint(h.get("cards").Object["status"]); strings.Contains(st, "s3cret-value") {
			t.Fatalf("the secret is in the status: %s", st)
		}
	}
}

// A Worker's secret comes from a Secret, is sent under its name, written once,
// and is never in the status.
func TestWorkerSecret(t *testing.T) {
	for _, kind := range []string{"WorkersScriptSecret", "WorkersForPlatformsScriptSecret"} {
		h := newHarness(t, kind)
		h.secret("api", map[string][]byte{"key": []byte("s3cret-value")})
		o := h.object("api-key")
		o.Object["spec"].(map[string]any)["secretRefs"] = map[string]any{"text": map[string]any{"name": "api", "key": "key"}}
		h.valid(o)
		h.create(o)
		h.sync("api-key")
		h.sync("api-key")
		if len(h.writes) != 1 || !strings.Contains(h.bodies(), `"name":"API_KEY"`) || !strings.Contains(h.bodies(), "s3cret-value") {
			t.Errorf("%s wrote %v: %s", kind, h.writes, h.bodies())
		}
		if st := fmt.Sprint(h.get("api-key").Object["status"]); strings.Contains(st, "s3cret-value") {
			t.Errorf("%s: the secret is in the status: %s", kind, st)
		}
	}
}

// Cloudflare takes a container's image only when the application is made, and
// may refuse a whole update that names it.
func TestContainerImageIsFixed(t *testing.T) {
	h := newHarness(t, "ContainersApplication")
	o := h.object("thumbnails")
	h.valid(o)
	h.create(o)
	h.sync("thumbnails")
	o = h.get("thumbnails")
	spec := o.Object["spec"].(map[string]any)
	spec["max_instances"] = int64(9)
	if err := h.client.Update(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	h.reconcile("thumbnails")
	last := h.sent[len(h.sent)-1]
	if !strings.Contains(last, `"max_instances":9`) || strings.Contains(last, "image") || strings.Contains(last, "scheduling_policy") {
		t.Errorf("the update sent %s", last)
	}
}
