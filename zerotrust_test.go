// Copyright 2026 High Five Labs
// SPDX-License-Identifier: Apache-2.0

package extensions

import (
	"context"
	"fmt"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
)

// An identity provider's client secret comes from a Secret, reaches
// Cloudflare, and is never in the status, though the fake answers it back.
func TestIdentityProviderSecret(t *testing.T) {
	for _, kind := range []string{"ZeroTrustAccessIdentityProvider", "ZeroTrustAccessZoneIdentityProvider"} {
		h := newHarness(t, kind)
		h.secret("idp", map[string][]byte{"secret": []byte("s3cret-value")})
		o := h.object("github")
		spec := o.Object["spec"].(map[string]any)
		spec["name"], spec["type"] = "GitHub", "github"
		spec["config"] = map[string]any{"client_id": "abc"}
		spec["secretRefs"] = map[string]any{"config.client_secret": map[string]any{"name": "idp", "key": "secret"}}
		h.valid(o)
		h.create(o)
		h.sync("github")
		h.sync("github")
		if len(h.writes) != 1 || !strings.Contains(h.bodies(), "s3cret-value") {
			t.Errorf("%s wrote %v: %s", kind, h.writes, h.bodies())
		}
		if st := fmt.Sprint(h.get("github").Object["status"]); strings.Contains(st, "s3cret-value") {
			t.Errorf("%s: the secret is in the status: %s", kind, st)
		}
	}
}

// A service token's client secret is answered once: it goes to the Secret the
// object names, stays there after later reads, and is never in the status.
func TestServiceTokenSecretIsKept(t *testing.T) {
	for _, kind := range []string{"ZeroTrustAccessServiceToken", "ZeroTrustAccessZoneServiceToken"} {
		h := newHarness(t, kind)
		h.once = map[string]any{"client_secret": "s3cret-value"}
		o := h.object("ci")
		o.Object["spec"].(map[string]any)["writeSecretRef"] = map[string]any{"name": "ci-token"}
		h.valid(o)
		h.create(o)
		h.sync("ci")
		h.sync("ci")
		if got := string(h.data("ci-token")["client_secret"]); got != "s3cret-value" {
			t.Errorf("%s: the Secret holds %q", kind, got)
		}
		if st := fmt.Sprint(h.get("ci").Object["status"]); strings.Contains(st, "s3cret-value") {
			t.Errorf("%s: the secret is in the status: %s", kind, st)
		}
	}
}

// An OIDC application's client secret is answered once too, inside saas_app.
func TestSaaSClientSecretIsKept(t *testing.T) {
	for _, kind := range []string{"ZeroTrustAccessApplication", "ZeroTrustAccessZoneApplication"} {
		h := newHarness(t, kind)
		h.once = map[string]any{"saas_app": map[string]any{"auth_type": "oidc", "client_id": "abc", "client_secret": "s3cret-value"}}
		o := h.object("wiki")
		spec := o.Object["spec"].(map[string]any)
		delete(spec, "domain")
		spec["type"], spec["saas_app"] = "saas", map[string]any{"auth_type": "oidc"}
		spec["writeSecretRef"] = map[string]any{"name": "wiki-oidc"}
		h.valid(o)
		h.create(o)
		h.sync("wiki")
		h.sync("wiki")
		if got := string(h.data("wiki-oidc")["saas_app.client_secret"]); got != "s3cret-value" {
			t.Errorf("%s: the Secret holds %q", kind, got)
		}
		if st := fmt.Sprint(h.get("wiki").Object["status"]); strings.Contains(st, "s3cret-value") {
			t.Errorf("%s: the secret is in the status: %s", kind, st)
		}
	}
}

// A list's items in another order are no change, and a changed list is
// replaced whole.
func TestListIsReplacedWhole(t *testing.T) {
	h := newHarness(t, "ZeroTrustList")
	o := h.object("offices")
	o.Object["spec"].(map[string]any)["items"] = []any{map[string]any{"value": "198.51.100.4"}, map[string]any{"value": "198.51.100.5"}}
	h.create(o)
	h.sync("offices")
	for _, c := range []struct {
		items  []any
		writes int
	}{
		{[]any{map[string]any{"value": "198.51.100.5"}, map[string]any{"value": "198.51.100.4"}}, 1},
		{[]any{map[string]any{"value": "198.51.100.5"}}, 2},
	} {
		got := h.get("offices")
		got.Object["spec"].(map[string]any)["items"] = c.items
		if err := h.client.Update(context.Background(), got); err != nil {
			t.Fatal(err)
		}
		h.sync("offices")
		if len(h.writes) != c.writes {
			t.Fatalf("%v wrote %v", c.items, h.writes)
		}
	}
	if !strings.HasPrefix(h.writes[1], "PUT ") {
		t.Errorf("updated with %s", h.writes[1])
	}
}

func (h *harness) data(name string) map[string][]byte {
	h.t.Helper()
	s := &corev1.Secret{}
	if err := h.client.Get(context.Background(), types.NamespacedName{Namespace: testNS, Name: name}, s); err != nil {
		h.t.Fatal(err)
	}
	return s.Data
}
