// Copyright 2026 High Five Labs
// SPDX-License-Identifier: Apache-2.0

package extensions

import (
	"context"
	"errors"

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
