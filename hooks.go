// Copyright 2026 High Five Labs
// SPDX-License-Identifier: Apache-2.0

package extensions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"

	"github.com/highfivelabs/krm-rest-runtime/descriptor"
	"github.com/highfivelabs/krm-rest-runtime/reconciler"
	"github.com/highfivelabs/krm-rest-runtime/rest"
)

// Hooks change request bodies the descriptors cannot describe.
var Hooks = map[string][]reconciler.Hook{
	// PUT /zones/{zone_id}/origin/cloud_regions/{origin_ip} wants the IP in
	// the body too ("must match the path parameter", else 400 "Invalid or
	// missing origin IP address"); a path parameter is never in the body.
	"OriginCloudRegion":         {ParamInBody("origin_ip")},
	"AccountLogExplorerDataset": {logDataset},
	"CloudforceOneEmailRule":    {ruleApproval},
	"CloudforceOneRule":         {ruleApproval},
	"LogExplorerDataset":        {logDataset},
}

// ParamInBody copies a path parameter into the request body.
func ParamInBody(name string) reconciler.Hook {
	return func(_ context.Context, _ *rest.Client, _ *descriptor.Kind, params map[string]string, body map[string]any) error {
		if v, ok := params[name]; ok {
			body[name] = v
		}
		return nil
	}
}

// logDataset fits a Log Explorer dataset's body to its call. A create takes
// neither enabled nor deletion_protection, and an update requires enabled: one
// the spec leaves out stays as Cloudflare has it.
func logDataset(ctx context.Context, c *rest.Client, k *descriptor.Kind, params map[string]string, body map[string]any) error {
	if params[k.ID.Param] == "" {
		delete(body, "enabled")
		delete(body, "deletion_protection")
		return nil
	}
	if _, set := body["enabled"]; set {
		return nil
	}
	path, err := rest.Expand(k.Read.Path, params)
	if err != nil {
		return err
	}
	answer, err := c.Do(ctx, k.Read.Method, path, nil)
	if errors.Is(err, rest.ErrNotFound) {
		return nil // made again
	}
	if err != nil {
		return err
	}
	if enabled, ok := reconciler.UnwrapResponse(k, answer)["enabled"]; ok {
		body["enabled"] = enabled
	}
	return nil
}

// ruleApproval keeps a Cloudforce One rule from being sent again while
// Cloudflare holds it for approval. A write it holds answers an approval and no
// rule, so without this each sync would ask the reviewers once more.
func ruleApproval(ctx context.Context, c *rest.Client, k *descriptor.Kind, params map[string]string, body map[string]any) error {
	id, name := params[k.ID.Param], fmt.Sprint(body["name"])
	last, err := lastApproval(ctx, c, params, id, name)
	if err != nil || last == nil {
		return err
	}
	proposed, _ := last["proposed_changes"].(map[string]any)
	approval := descriptor.Text(last["id"])
	switch last["status"] {
	case "pending":
		return fmt.Errorf("the rule's %v waits for approval %s in Cloudflare", last["change_type"], approval)
	case "rejected", "cancelled":
		if last["change_type"] != "delete" && sameRule(proposed, body) {
			return fmt.Errorf("approval %s for this rule was %v in Cloudflare: change the spec to send it again", approval, last["status"])
		}
	case "approved":
		if id != "" {
			return nil
		}
		made, _ := proposed["id"].(string)
		if made == "" {
			made, _ = last["rule_id"].(string)
		}
		if made == "" {
			return nil
		}
		path, err := rest.Expand("/accounts/{account_id}/cloudforce-one/rules/{id}", map[string]string{"account_id": params["account_id"], "id": made})
		if err != nil {
			return err
		}
		if _, err := c.Do(ctx, http.MethodGet, path, nil); errors.Is(err, rest.ErrNotFound) {
			return nil // deleted since
		} else if err != nil {
			return err
		}
		return fmt.Errorf("Cloudflare has a rule named %q, made by approval %s: annotate this object with %s: %s to manage it", name, approval, reconciler.AnnAdoptID, made)
	}
	return nil
}

// lastApproval is the newest approval asked for a rule's changes or, without
// an ID, for making a rule of that name; nil for none, and for a token that
// may not read approvals.
func lastApproval(ctx context.Context, c *rest.Client, params map[string]string, id, name string) (map[string]any, error) {
	path, err := rest.Expand("/accounts/{account_id}/cloudforce-one/rules/approvals", params)
	if err != nil {
		return nil, err
	}
	query := map[string]string{"status": "all", "latest_only": "true"}
	if id == "" {
		query["change_type"] = "create"
	} else {
		query["rule_id"] = id
	}
	var last map[string]any
	for offset := 0; ; {
		query["offset"] = fmt.Sprint(offset)
		answer, err := c.Do(ctx, http.MethodGet, rest.WithQuery(path, query), nil)
		var refused *rest.APIError
		if errors.Is(err, rest.ErrNotFound) || (errors.As(err, &refused) && refused.Status == http.StatusForbidden) {
			return nil, nil
		}
		if err != nil {
			return nil, fmt.Errorf("reading the rule's approvals: %w", err)
		}
		page, _ := answer.(map[string]any)
		list, _ := page["approvals"].([]any)
		for _, e := range list {
			a, _ := e.(map[string]any)
			if id == "" && a["rule_name"] != name || id != "" && a["change_type"] == "create" {
				continue
			}
			if last == nil || number(a["id"]) > number(last["id"]) {
				last = a
			}
		}
		offset += len(list)
		if len(list) == 0 || float64(offset) >= number(page["total"]) {
			return last, nil
		}
	}
}

// sameRule reports whether a proposal asked for what the body would ask for
// again. An email rule's is the JSON it was written from.
func sameRule(proposed, body map[string]any) bool {
	source, _ := proposed["structured_source"].(string)
	var from map[string]any
	written := json.Unmarshal([]byte(source), &from) == nil
	if written {
		proposed = from
	}
	for f, want := range body {
		if f == "commit_message" || f == "meta" && !written {
			continue // not part of a proposal
		}
		if !reflect.DeepEqual(plain(proposed[f]), plain(want)) {
			return false
		}
	}
	return true
}

// plain is v as JSON decodes it, whatever types it was built from.
func plain(v any) any {
	var out any
	if raw, err := json.Marshal(v); err != nil || json.Unmarshal(raw, &out) != nil {
		return v
	}
	return out
}

func number(v any) float64 {
	n, _ := plain(v).(float64)
	return n
}
