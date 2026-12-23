// Copyright 2026 High Five Labs
// SPDX-License-Identifier: Apache-2.0

package extensions

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/highfivelabs/krm-rest-runtime/descriptor"
	"sigs.k8s.io/yaml"
)

// A bucket's jurisdiction is a header on every call: with another value the
// bucket reads as missing, and an empty one would be made there. The API
// server refuses the change.
func TestJurisdictionIsFixed(t *testing.T) {
	f, err := descriptor.Parse(Types)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, k := range f.Kinds {
		if !slices.Contains(k.QueryFields, "jurisdiction") {
			continue
		}
		n++
		raw, err := os.ReadFile(filepath.Join("config/crds", k.Group+"_"+k.Plural+".yaml"))
		if err != nil {
			t.Fatal(err)
		}
		var crd struct {
			Spec struct {
				Versions []struct {
					Schema struct {
						OpenAPIV3Schema struct {
							Properties map[string]struct {
								Properties map[string]struct {
									Default     any `json:"default"`
									Validations []struct {
										Rule string `json:"rule"`
									} `json:"x-kubernetes-validations"`
								} `json:"properties"`
							} `json:"properties"`
						} `json:"openAPIV3Schema"`
					} `json:"schema"`
				} `json:"versions"`
			} `json:"spec"`
		}
		if err := yaml.Unmarshal(raw, &crd); err != nil {
			t.Fatal(err)
		}
		j := crd.Spec.Versions[0].Schema.OpenAPIV3Schema.Properties["spec"].Properties["jurisdiction"]
		// The default matters too: a rule on a field that was absent does not run.
		if j.Default != "default" || len(j.Validations) != 1 || j.Validations[0].Rule != "self == oldSelf" {
			t.Errorf("%s: spec.jurisdiction can change: default %v, rules %v", k.Kind, j.Default, j.Validations)
		}
	}
	if n != 3 {
		t.Errorf("%d kinds take a jurisdiction, want 3", n)
	}
}

// Secrets a user puts inside an object of the spec never reach the status,
// even if an answer repeats them.
func TestNestedSecretsStayOutOfStatus(t *testing.T) {
	f, err := descriptor.Parse(Types)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{
		"PagesProject":                        {"deployment_configs.preview.env_vars", "deployment_configs.production.env_vars"},
		"ZeroTrustAccessApplication":          {"saas_app.client_secret", "scim_config.authentication"},
		"ZeroTrustAccessZoneApplication":      {"saas_app.client_secret", "scim_config.authentication"},
		"ZeroTrustAccessIdentityProvider":     {"config.client_secret"},
		"ZeroTrustAccessZoneIdentityProvider": {"config.client_secret"},
	}
	for _, k := range f.Kinds {
		for _, field := range want[k.Kind] {
			if !slices.Contains(k.SecretOutputs, field) {
				t.Errorf("%s: %s can reach the status", k.Kind, field)
			}
			if !slices.Contains(k.WriteOnly, field) {
				t.Errorf("%s: %s is compared with what the API reads back", k.Kind, field)
			}
		}
		delete(want, k.Kind)
	}
	for kind := range want {
		t.Errorf("no kind %s", kind)
	}
}
