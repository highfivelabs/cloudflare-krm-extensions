// Copyright 2026 High Five Labs
// SPDX-License-Identifier: Apache-2.0

package extensions

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/highfivelabs/krm-rest-runtime/descriptor"
)

// Cloudflare changes or deletes a spend policy only over the version it holds,
// which goes up with every change.
func TestSpendPolicySendsItsVersion(t *testing.T) {
	h := newHarness(t, "SpendPolicy")
	version := 1
	h.answer = func(method string, result map[string]any) {
		if method == "PUT" {
			version++
		}
		result["version"] = version
	}
	h.create(h.object("limit"))
	h.sync("limit")
	for _, cents := range []int64{60000, 70000} {
		o := h.get("limit")
		o.Object["spec"].(map[string]any)["threshold_cents"] = cents
		if err := h.client.Update(context.Background(), o); err != nil {
			t.Fatal(err)
		}
		h.reconcile("limit")
	}
	if err := h.client.Delete(context.Background(), h.get("limit")); err != nil {
		t.Fatal(err)
	}
	h.reconcile("limit")
	if want := []string{"", "1", "2", "3"}; !slices.Equal(h.match, want) {
		t.Errorf("%v sent If-Match %q, want %q", h.writes, h.match, want)
	}
}

// The path's account shares; the body's is the one to leave out. One field for
// both would leave out the account that shares.
func TestExcludedRecipientIsNotTheSharer(t *testing.T) {
	h := newHarness(t, "ShareExcludedRecipient")
	o := h.object("partner")
	h.valid(o)
	h.create(o)
	h.sync("partner")
	spec := o.Object["spec"].(map[string]any)
	if !strings.HasPrefix(h.writes[0], fmt.Sprintf("POST /accounts/%s/shares/", spec["accountID"])) ||
		h.sent[0] != fmt.Sprintf(`{"account_id":%q}`, spec["account_id"]) || spec["account_id"] == spec["accountID"] {
		t.Errorf("wrote %s %s", h.writes[0], h.sent[0])
	}
}

// Tags are read and deleted by the resource's ID in the query, so the object
// needs it, and it is fixed: another would leave the first one's tags.
func TestTagsNameTheirResource(t *testing.T) {
	f, err := descriptor.Parse(Types)
	if err != nil {
		t.Fatal(err)
	}
	for kind, fields := range map[string][]string{
		"AccountResourceTagSet": {"resource_id", "resource_type"},
		"ZoneResourceTagSet":    {"resource_id", "resource_type"},
	} {
		h := newHarness(t, kind)
		h.valid(h.object("tags"))
		k := f.Kinds[slices.IndexFunc(f.Kinds, func(k descriptor.Kind) bool { return k.Kind == kind })]
		for _, field := range fields {
			o := h.object("tags")
			delete(o.Object["spec"].(map[string]any), field)
			if len(h.problems(o)) == 0 {
				t.Errorf("%s: the API server takes no %s", kind, field)
			}
			if v := specField(t, k, field).Validations; len(v) != 1 || v[0].Rule != "self == oldSelf" {
				t.Errorf("%s: spec.%s can change: %v", kind, field, v)
			}
		}
	}
}

// A repository's token is answered once, when it is made: it goes to the
// Secret and not to the status.
func TestRepositoryTokenIsSaved(t *testing.T) {
	h := newHarness(t, "ArtifactsRepository")
	h.answer = func(method string, result map[string]any) {
		delete(result, "token")
		if method == "POST" {
			result["token"] = "t0ken-value"
		}
	}
	o := h.object("website")
	o.Object["spec"].(map[string]any)["writeSecretRef"] = map[string]any{"name": "website-token"}
	h.valid(o)
	h.create(o)
	h.sync("website")
	h.sync("website")
	if got := string(h.data("website-token")["token"]); got != "t0ken-value" {
		t.Errorf("the Secret has %q", got)
	}
	if st := fmt.Sprint(h.get("website").Object["status"]); strings.Contains(st, "t0ken-value") {
		t.Errorf("the token is in the status: %s", st)
	}
}

// Cloudflare answers a write of these kinds in another shape than a read. Each
// must still be written once, and again only when its spec changes.
func TestWritesAnsweredInAnotherShape(t *testing.T) {
	for _, c := range []struct {
		kind, field string
		to          any
		reply       func(method string, result any) any
	}{
		// A list of the ramps made.
		{kind: "MagicSiteRamp", reply: func(method string, result any) any {
			if made, ok := result.(map[string]any); ok && method == "POST" {
				return []any{made}
			}
			return result
		}},
		{kind: "MagicInterconnect", field: "description", to: "Chicago 2", reply: func(method string, result any) any {
			if method == "PUT" {
				return map[string]any{"modified": true, "modified_interconnect": result.(map[string]any)["interconnect"]}
			}
			return result
		}},
		// Nothing.
		{kind: "AccountBusinessProfile", field: "business_name", to: "Example Inc", reply: func(method string, result any) any {
			if method == "PUT" {
				return map[string]any{}
			}
			return result
		}},
	} {
		t.Run(c.kind, func(t *testing.T) {
			h := newHarness(t, c.kind)
			h.reply = c.reply
			o := h.object("one")
			h.valid(o)
			h.create(o)
			h.reconcile("one")
			h.reconcile("one")
			first := len(h.writes)
			if first != 1 {
				t.Errorf("wrote %v", h.writes)
			}
			if c.field == "" {
				return
			}
			o = h.get("one")
			o.Object["spec"].(map[string]any)[c.field] = c.to
			if err := h.client.Update(context.Background(), o); err != nil {
				t.Fatal(err)
			}
			h.reconcile("one")
			h.reconcile("one")
			if len(h.writes) != first+1 {
				t.Errorf("after a change wrote %v", h.writes)
			}
		})
	}
}

// Fields Cloudflare gives a CNI, and requires in its PUT, go back as it gave
// them.
func TestCniUpdateSendsItsAddresses(t *testing.T) {
	h := newHarness(t, "NetworkInterconnectCni")
	h.create(h.object("ord"))
	h.sync("ord")
	o := h.get("ord")
	o.Object["spec"].(map[string]any)["magic"].(map[string]any)["mtu"] = int64(1400)
	if err := h.client.Update(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	h.reconcile("ord")
	last := h.sent[len(h.sent)-1]
	for _, field := range []string{"id", "cust_ip", "p2p_ip", "account", "interconnect", "magic"} {
		if !strings.Contains(last, fmt.Sprintf("%q:", field)) {
			t.Errorf("the PUT has no %s: %s", field, last)
		}
	}
}

// Google Cloud's pairing key comes from a Secret and stays out of the status.
func TestInterconnectPairingKey(t *testing.T) {
	h := newHarness(t, "NetworkInterconnect")
	h.secret("google", map[string][]byte{"key": []byte("s3cret-value")})
	o := h.object("partner")
	o.Object["spec"].(map[string]any)["secretRefs"] = map[string]any{"pairing_key": map[string]any{"name": "google", "key": "key"}}
	h.valid(o)
	h.create(o)
	h.sync("partner")
	h.sync("partner")
	if len(h.writes) != 1 || !strings.Contains(h.bodies(), "s3cret-value") {
		t.Errorf("wrote %v: %s", h.writes, h.bodies())
	}
	if st := fmt.Sprint(h.get("partner").Object["status"]); strings.Contains(st, "s3cret-value") {
		t.Errorf("the key is in the status: %s", st)
	}
}

// A secret build variable's value comes from a Secret, and null removes one:
// Cloudflare keeps a variable the update leaves out.
func TestBuildVariables(t *testing.T) {
	h := newHarness(t, "WorkersBuildConfiguration")
	h.secret("npm", map[string][]byte{"token": []byte("s3cret-value")})
	o := h.object("site")
	settings := o.Object["spec"].(map[string]any)["production_settings"].(map[string]any)
	settings["environment_variables"] = map[string]any{"NPM_TOKEN": map[string]any{"is_secret": true}}
	o.Object["spec"].(map[string]any)["secretRefs"] = map[string]any{
		"production_settings.environment_variables.NPM_TOKEN.value": map[string]any{"name": "npm", "key": "token"}}
	h.valid(o)
	h.create(o)
	h.sync("site")
	if !strings.Contains(h.bodies(), "s3cret-value") {
		t.Errorf("the value was not sent: %s", h.bodies())
	}
	if st := fmt.Sprint(h.get("site").Object["status"]); strings.Contains(st, "s3cret-value") {
		t.Errorf("the value is in the status: %s", st)
	}
	o = h.get("site")
	spec := o.Object["spec"].(map[string]any)
	delete(spec, "secretRefs")
	spec["production_settings"].(map[string]any)["environment_variables"] = map[string]any{"NPM_TOKEN": nil}
	h.valid(o)
	if err := h.client.Update(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	h.reconcile("site")
	if last := h.sent[len(h.sent)-1]; !strings.Contains(last, `"NPM_TOKEN":null`) {
		t.Errorf("the update sent %s", last)
	}
}

// Cloudflare protects a new dataset and refuses to delete it until an update
// takes the protection off. A create takes neither field; an update requires
// enabled, which stays as Cloudflare has it.
func TestLogDatasetProtection(t *testing.T) {
	for _, kind := range []string{"AccountLogExplorerDataset", "LogExplorerDataset"} {
		h := newHarness(t, kind)
		enabled, protected := false, true
		h.answer = func(_ string, result map[string]any) {
			result["enabled"], result["deletion_protection"] = enabled, protected
		}
		o := h.object("logs")
		spec := o.Object["spec"].(map[string]any)
		spec["deletion_protection"] = false
		h.valid(o)
		h.create(o)
		h.sync("logs")
		if strings.Contains(h.sent[0], "deletion_protection") || strings.Contains(h.sent[0], "enabled") {
			t.Errorf("%s: the create sent %s", kind, h.sent[0])
		}
		h.reconcile("logs")
		last := h.sent[len(h.sent)-1]
		if !strings.HasPrefix(h.writes[len(h.writes)-1], "PUT ") || !strings.Contains(last, `"deletion_protection":false`) || !strings.Contains(last, `"enabled":false`) {
			t.Errorf("%s: %s sent %s", kind, h.writes[len(h.writes)-1], last)
		}
		protected = false
		n := len(h.writes)
		h.reconcile("logs")
		if len(h.writes) != n {
			t.Errorf("%s: wrote again: %v", kind, h.writes)
		}
	}
}

// Cloudflare answers a tunnel's update under another name than a read, and
// that answer is the status until the next read: a BGP key from a Secret stays
// out of it there too.
func TestBGPKeyStaysOutOfStatusAfterAnUpdate(t *testing.T) {
	for kind, name := range map[string]string{
		"MagicWanGreTunnel":   "modified_gre_tunnel",
		"MagicWanIpsecTunnel": "modified_ipsec_tunnel",
		"MagicInterconnect":   "modified_interconnect",
	} {
		h := newHarness(t, kind)
		h.secret("bgp", map[string][]byte{"key": []byte("s3cret-value")})
		h.reply = func(method string, result any) any {
			m, _ := result.(map[string]any)
			if inner, ok := m["interconnect"].(map[string]any); ok {
				m = inner
			}
			if method != "PUT" {
				return result
			}
			return map[string]any{"modified": true, name: m}
		}
		o := h.object("ord")
		spec := o.Object["spec"].(map[string]any)
		spec["bgp"] = map[string]any{"customer_asn": int64(65001)}
		spec["secretRefs"] = map[string]any{"bgp.md5_key": map[string]any{"name": "bgp", "key": "key"}}
		h.valid(o)
		h.create(o)
		h.reconcile("ord")
		o = h.get("ord")
		o.Object["spec"].(map[string]any)["mtu"] = int64(1400)
		if err := h.client.Update(context.Background(), o); err != nil {
			t.Fatal(err)
		}
		h.reconcile("ord")
		if last := h.writes[len(h.writes)-1]; !strings.HasPrefix(last, "PUT ") || !strings.Contains(h.sent[len(h.sent)-1], "s3cret-value") {
			t.Errorf("%s: %s sent %s", kind, last, h.sent[len(h.sent)-1])
		}
		if st := fmt.Sprint(h.get("ord").Object["status"]); strings.Contains(st, "s3cret-value") {
			t.Errorf("%s: the key is in the status: %s", kind, st)
		}
	}
}

// Cloudflare holds some rules for approval and answers no rule for them. The
// object says so, and asks the reviewers once.
func TestRuleWaitsForApproval(t *testing.T) {
	const made = "0f8fad5b-d9cb-469f-a165-70867728950e"
	h := newHarness(t, "CloudforceOneRule")
	var approvals []map[string]any
	held, exists := true, false
	h.serve = func(w http.ResponseWriter, req *http.Request) bool {
		code, answer := http.StatusOK, any(nil)
		switch q := req.URL.Query(); {
		case strings.HasSuffix(req.URL.Path, "/approvals"):
			if q.Get("status") != "all" {
				t.Errorf("approvals read with %s", req.URL.RawQuery)
			}
			found := []map[string]any{}
			for _, a := range approvals {
				if (q.Get("change_type") == "" || a["change_type"] == q.Get("change_type")) && (q.Get("rule_id") == "" || a["rule_id"] == q.Get("rule_id")) {
					found = append(found, a)
				}
			}
			answer = map[string]any{"approvals": found, "total": len(found)}
		case held && (req.Method == http.MethodPost || req.Method == http.MethodPut):
			change, id := "create", ""
			if req.Method == http.MethodPut {
				change, id = "update", path.Base(req.URL.Path)
			}
			var sent map[string]any
			if err := json.Unmarshal([]byte(h.sent[len(h.sent)-1]), &sent); err != nil {
				t.Error(err)
			}
			n := len(approvals) + 1
			approvals = append(approvals, map[string]any{"id": n, "status": "pending", "change_type": change, "rule_id": id, "rule_name": "block-miners", "commit_message": sent["commit_message"],
				"proposed_changes": map[string]any{"type": change, "id": made}})
			code, answer = http.StatusAccepted, map[string]any{"approval_id": n, "message": "pending"}
		case strings.HasSuffix(req.URL.Path, made) && exists:
			answer = map[string]any{"id": made}
		default:
			return false
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		if err := json.NewEncoder(w).Encode(answer); err != nil {
			t.Error(err)
		}
		return true
	}
	asked := func(want int) {
		t.Helper()
		if len(approvals) != want {
			t.Errorf("asked %d times, not %d", len(approvals), want)
		}
	}
	h.create(h.object("held"))
	h.fails("held", "no \"id\"")
	h.fails("held", "create waits for approval 1")
	h.fails("held", "create waits for approval 1")
	approvals[0]["status"] = "rejected"
	h.fails("held", "create was rejected")
	asked(1)
	approvals[0]["status"], exists = "approved", true
	h.fails("held", "krm.hfl.dev/adopt-id: "+made)
	asked(1)

	// A rule applied at once, and a later change to it that is held.
	approvals, held = nil, false
	h.create(h.object("rule"))
	h.sync("rule")
	held = true
	o := h.get("rule")
	o.Object["spec"].(map[string]any)["enabled"] = false
	if err := h.client.Update(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	h.reconcile("rule")
	asked(1)
	h.fails("rule", "update waits for approval 1")
	approvals[0]["status"] = "cancelled"
	h.fails("rule", "update was cancelled")
	asked(1)
	o = h.get("rule")
	o.Object["spec"].(map[string]any)["commit_message"] = "Noisy since the last release"
	if err := h.client.Update(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	h.reconcile("rule")
	h.fails("rule", "update waits for approval 2")
	asked(2)
	approvals[1]["status"], held = "approved", false
	h.sync("rule")
}

// An item is made alone, as an object: a list would answer a count and no ID.
func TestCollectionItemIsMadeAlone(t *testing.T) {
	h := newHarness(t, "CloudforceOneCollectionItem")
	o := h.object("item")
	h.valid(o)
	h.create(o)
	if id := h.sync("item"); id == "" || !strings.Contains(h.sent[0], `"data":{"domain":"example.com"}`) {
		t.Errorf("ID %q, sent %s", id, h.sent[0])
	}
	o = h.object("list")
	o.Object["spec"].(map[string]any)["data"] = []any{map[string]any{"domain": "example.com"}}
	if len(h.problems(o)) == 0 {
		t.Error("a list of items is accepted")
	}
}
