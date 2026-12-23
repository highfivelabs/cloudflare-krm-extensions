// Copyright 2026 High Five Labs
// SPDX-License-Identifier: Apache-2.0

package extensions

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/highfivelabs/krm-rest-runtime/descriptor"
	"sigs.k8s.io/yaml"
)

type fieldSchema struct {
	Default     any `json:"default"`
	Validations []struct {
		Rule string `json:"rule"`
	} `json:"x-kubernetes-validations"`
}

// specField is a spec field of a kind's CRD.
func specField(t *testing.T, k descriptor.Kind, field string) fieldSchema {
	t.Helper()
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
							Properties map[string]fieldSchema `json:"properties"`
						} `json:"properties"`
					} `json:"openAPIV3Schema"`
				} `json:"schema"`
			} `json:"versions"`
		} `json:"spec"`
	}
	if err := yaml.Unmarshal(raw, &crd); err != nil {
		t.Fatal(err)
	}
	return crd.Spec.Versions[0].Schema.OpenAPIV3Schema.Properties["spec"].Properties[field]
}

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
		j := specField(t, k, "jurisdiction")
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
		"MagicInterconnect":                   {"bgp.md5_key"},
		"MagicWanGreTunnel":                   {"bgp.md5_key"},
		"MagicWanIpsecTunnel":                 {"bgp.md5_key"},
		"NetworkInterconnectCni":              {"bgp.md5_key"},
		"PagesProject":                        {"deployment_configs.preview.env_vars", "deployment_configs.production.env_vars"},
		"ZeroTrustAccessApplication":          {"saas_app.client_secret", "scim_config.authentication"},
		"ZeroTrustAccessZoneApplication":      {"saas_app.client_secret", "scim_config.authentication"},
		"WorkersBuildConfiguration":           {"previews_base_config.environment_variables", "production_settings.environment_variables"},
		"ZeroTrustAccessIdentityProvider":     {"config.client_secret"},
		"ZeroTrustAccessZoneIdentityProvider": {"config.client_secret"},
	}
	for _, k := range f.Kinds {
		for _, field := range want[k.Kind] {
			if !slices.Contains(k.SecretOutputs, field) {
				t.Errorf("%s: %s can reach the status", k.Kind, field)
			}
			if field != "bgp.md5_key" && !slices.Contains(k.WriteOnly, field) {
				t.Errorf("%s: %s is compared with what the API reads back", k.Kind, field)
			}
		}
		delete(want, k.Kind)
	}
	for kind := range want {
		t.Errorf("no kind %s", kind)
	}
}

// A Pages variable whose value comes from a Secret is one the API server
// takes, and the controller sends the Secret's value and keeps it out of the
// status.
func TestPagesVariableFromSecret(t *testing.T) {
	h := newHarness(t, "PagesProject")
	h.secret("api", map[string][]byte{"key": []byte("s3cret-value")})
	o := h.object("site")
	spec := o.Object["spec"].(map[string]any)
	spec["deployment_configs"] = map[string]any{"production": map[string]any{
		"env_vars": map[string]any{"API_KEY": map[string]any{"type": "secret_text"}}}}
	spec["secretRefs"] = map[string]any{"deployment_configs.production.env_vars.API_KEY.value": map[string]any{"name": "api", "key": "key"}}
	h.valid(o)
	h.create(o)
	h.sync("site")
	if !strings.Contains(h.bodies(), "s3cret-value") {
		t.Errorf("the value was not sent: %s", h.bodies())
	}
	if st := fmt.Sprint(h.get("site").Object["status"]); strings.Contains(st, "s3cret-value") {
		t.Errorf("the value is in the status: %s", st)
	}
}

// A CRD's plural, singular and kind are names in its group. The API server
// serves only the first of two CRDs that share one.
func TestNamesAreUnique(t *testing.T) {
	f, err := descriptor.Parse(Types)
	if err != nil {
		t.Fatal(err)
	}
	owner := map[string]string{}
	for _, k := range f.Kinds {
		for _, name := range slices.Compact([]string{strings.ToLower(k.Kind), k.Plural}) {
			if other, taken := owner[k.Group+"/"+name]; taken {
				t.Errorf("%s and %s are both named %s in %s", other, k.Kind, name, k.Group)
			}
			owner[k.Group+"/"+name] = k.Kind
		}
	}
}

// An Access certificate's update takes no certificate, and a read answers
// none: the API server refuses a new one rather than let it be ignored, and
// one from elsewhere, which could change unseen.
func TestAccessCertificateIsFixed(t *testing.T) {
	f, err := descriptor.Parse(Types)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, k := range f.Kinds {
		if k.Kind != "ZeroTrustAccessMtlsCertificate" && k.Kind != "ZeroTrustAccessZoneMtlsCertificate" {
			continue
		}
		n++
		if c := specField(t, k, "certificate"); len(c.Validations) != 1 || c.Validations[0].Rule != "self == oldSelf" {
			t.Errorf("%s: spec.certificate can change: %v", k.Kind, c.Validations)
		}
		if !slices.Contains(k.CreateOnly, "certificate") {
			t.Errorf("%s: an update sends the certificate", k.Kind)
		}
		h := newHarness(t, k.Kind)
		o := h.object("ca")
		spec := o.Object["spec"].(map[string]any)
		spec["certificate"] = "-----BEGIN CERTIFICATE-----"
		h.valid(o)
		delete(spec, "certificate")
		for _, refs := range []string{"secretRefs", "fieldRefs"} {
			spec[refs] = map[string]any{"certificate": map[string]any{"name": "ca", "key": "ca.crt", "kind": "OriginCaCertificate"}}
			if len(h.problems(o)) == 0 {
				t.Errorf("%s: the API server takes a certificate from spec.%s", k.Kind, refs)
			}
			delete(spec, refs)
		}
	}
	if n != 2 {
		t.Errorf("found %d of the 2 kinds", n)
	}
}
