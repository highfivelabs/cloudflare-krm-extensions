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
		h.answer = onCreate(map[string]any{"client_secret": "s3cret-value"})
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
		h.answer = onCreate(map[string]any{"saas_app": map[string]any{"auth_type": "oidc", "client_id": "abc", "client_secret": "s3cret-value"}})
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

// onCreate adds fields to a create's answer, and to no other.
func onCreate(fields map[string]any) func(string, map[string]any) {
	return func(method string, result map[string]any) {
		if method == http.MethodPost {
			maps.Copy(result, fields)
		}
	}
}

// An application's policies are read back as whole objects. One given by its
// ID is the same policy, not a change; a plain ID is refused, as it would be
// written again at every sync.
func TestApplicationPolicyByID(t *testing.T) {
	h := newHarness(t, "ZeroTrustAccessApplication")
	h.answer = func(_ string, result map[string]any) {
		if ps, ok := result["policies"].([]any); ok {
			for _, p := range ps {
				maps.Copy(p.(map[string]any), map[string]any{"name": "Allow staff", "decision": "allow", "precedence": 1})
			}
		}
	}
	o := h.object("wiki")
	o.Object["spec"].(map[string]any)["policies"] = []any{map[string]any{"id": "f174e90a-fafe-4643-bbbc-4a0ed4fc8415"}}
	h.valid(o)
	h.create(o)
	h.sync("wiki")
	h.sync("wiki")
	if len(h.writes) != 1 {
		t.Errorf("wrote %v", h.writes)
	}
	o.Object["spec"].(map[string]any)["policies"] = []any{"f174e90a-fafe-4643-bbbc-4a0ed4fc8415"}
	if len(h.problems(o)) == 0 {
		t.Error("the API server takes a plain ID")
	}
}

// Every type of application keeps the fields of its own: the spec describes
// one variant a type, and a field two of them share takes either's values.
func TestApplicationVariants(t *testing.T) {
	h := newHarness(t, "ZeroTrustAccessApplication")
	for name, spec := range map[string]map[string]any{
		"private": {"accountID": "a", "name": "db", "type": "self_hosted", "destinations": []any{
			map[string]any{"type": "private", "cidr": "10.5.0.0/24", "port_range": "80-90", "l4_protocol": "tcp"}}},
		"rdp": {"accountID": "a", "name": "desk", "type": "rdp", "domain": "rdp.example.com", "target_criteria": []any{
			map[string]any{"port": int64(3389), "protocol": "RDP", "target_attributes": map[string]any{"hostname": []any{"desk"}}}}},
		"infrastructure": {"accountID": "a", "name": "ssh", "type": "infrastructure", "target_criteria": []any{
			map[string]any{"port": int64(22), "protocol": "SSH", "target_attributes": map[string]any{"hostname": []any{"host"}}}}},
	} {
		o := h.object(name)
		o.Object["spec"] = spec
		h.valid(o)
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
	// Cloudflare would keep the items, so an address would stay allowed.
	o.Object["spec"].(map[string]any)["items"] = []any{}
	if len(h.problems(o)) == 0 {
		t.Error("the API server takes an empty list")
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
