// Copyright 2026 High Five Labs
// SPDX-License-Identifier: Apache-2.0

package extensions

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/highfivelabs/krm-rest-runtime/crdcheck"
	"github.com/highfivelabs/krm-rest-runtime/descriptor"
	apifake "github.com/highfivelabs/krm-rest-runtime/fake"
	"github.com/highfivelabs/krm-rest-runtime/reconciler"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// harness runs one kind's controller against the fake API and records what
// it writes there, for tests of what a user of one kind meets.
type harness struct {
	t      *testing.T
	kind   *descriptor.Kind
	client client.Client
	r      *reconciler.Reconciler
	writes []string // "POST /certificates"
	sent   []string // each write's body
	match  []string // each write's If-Match header
	// answer changes what the API answers in result.
	answer func(method string, result map[string]any)
	// reply answers another result in its place.
	reply func(method string, result any) any
	// serve answers a request itself when it returns true.
	serve func(w http.ResponseWriter, req *http.Request) bool
}

const testNS = "default"

func newHarness(t *testing.T, kind string) *harness {
	t.Helper()
	f, err := descriptor.Parse(Types)
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t}
	for i := range f.Kinds {
		if f.Kinds[i].Kind == kind {
			h.kind = &f.Kinds[i]
		}
	}
	if h.kind == nil {
		t.Fatalf("no kind %s", kind)
	}
	api := apifake.New(f)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet {
			body, _ := io.ReadAll(req.Body)
			req.Body = io.NopCloser(bytes.NewReader(body))
			h.writes = append(h.writes, req.Method+" "+req.URL.Path)
			h.sent = append(h.sent, string(body))
			h.match = append(h.match, req.Header.Get("If-Match"))
		}
		if h.serve != nil && h.serve(w, req) {
			return
		}
		if h.answer == nil && h.reply == nil {
			api.ServeHTTP(w, req)
			return
		}
		rec := httptest.NewRecorder()
		api.ServeHTTP(rec, req)
		if rec.Body.Len() == 0 {
			w.WriteHeader(rec.Code)
			return
		}
		var answer map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
			t.Error(err)
		}
		if result, ok := answer["result"].(map[string]any); ok && h.answer != nil {
			h.answer(req.Method, result)
		}
		if h.reply != nil {
			answer["result"] = h.reply(req.Method, answer["result"])
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(rec.Code)
		if err := json.NewEncoder(w).Encode(answer); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(srv.Close)

	mapper := meta.NewDefaultRESTMapper(nil)
	mapper.Add(h.kind.GVK(), meta.RESTScopeNamespace)
	mapper.Add(f.ConnectionGVK(), meta.RESTScopeNamespace)
	mapper.Add(corev1.SchemeGroupVersion.WithKind("Secret"), meta.RESTScopeNamespace)
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	conn := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{
		"baseURL": srv.URL, "secretRef": map[string]any{"name": "creds"}}}}
	conn.SetGroupVersionKind(f.ConnectionGVK())
	conn.SetNamespace(testNS)
	conn.SetName("default")
	h.client = fake.NewClientBuilder().WithScheme(scheme).WithRESTMapper(mapper).
		WithStatusSubresource(h.object("")).WithObjects(conn).Build()
	h.r = &reconciler.Reconciler{Client: h.client, Kind: h.kind, Vendor: Vendor, Connection: f.ConnectionGVK(),
		Hooks: Hooks[h.kind.Kind], Kinds: reconciler.KindsByName(f)}
	creds := map[string][]byte{}
	for _, key := range Vendor.CredentialKeys {
		creds[key] = []byte("test-" + key)
	}
	h.secret("creds", creds)
	return h
}

// object is the kind's sample under a name, not yet in the cluster.
func (h *harness) object(name string) *unstructured.Unstructured {
	o := &unstructured.Unstructured{Object: map[string]any{"spec": runtime.DeepCopyJSONValue(map[string]any(h.kind.Sample))}}
	o.SetGroupVersionKind(h.kind.GVK())
	o.SetNamespace(testNS)
	o.SetName(name)
	return o
}

func (h *harness) secret(name string, data map[string][]byte) {
	h.t.Helper()
	h.create(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: testNS, Name: name}, Data: data})
}

func (h *harness) create(o client.Object) {
	h.t.Helper()
	if err := h.client.Create(context.Background(), o); err != nil {
		h.t.Fatal(err)
	}
}

// valid fails the test unless the API server would take the object.
func (h *harness) valid(o *unstructured.Unstructured) {
	h.t.Helper()
	for _, p := range h.problems(o) {
		h.t.Errorf("the API server refuses %s: %v", o.GetName(), p)
	}
}

// problems are what the API server would refuse the object for.
func (h *harness) problems(o *unstructured.Unstructured) []crdcheck.Problem {
	h.t.Helper()
	crds, err := crdcheck.Load(os.DirFS("config/crds"))
	if err != nil {
		h.t.Fatal(err)
	}
	problems, err := crdcheck.Validate(crdcheck.Schema(crds[h.kind.Kind+"."+h.kind.Group], h.kind.Version), o.Object)
	if err != nil {
		h.t.Fatal(err)
	}
	return problems
}

func (h *harness) get(name string) *unstructured.Unstructured {
	h.t.Helper()
	got := h.object(name)
	if err := h.client.Get(context.Background(), types.NamespacedName{Namespace: testNS, Name: name}, got); err != nil {
		h.t.Fatal(err)
	}
	return got
}

// sync reconciles the object once and returns its ID; it must be Ready.
func (h *harness) sync(name string) string {
	h.t.Helper()
	h.reconcile(name)
	got := h.get(name)
	conds, _, _ := unstructured.NestedSlice(got.Object, "status", "conditions")
	if len(conds) == 0 || conds[0].(map[string]any)["status"] != "True" {
		h.t.Fatalf("%s is not Ready: %v", name, conds)
	}
	id, _, _ := unstructured.NestedString(got.Object, "status", "id")
	return id
}

func (h *harness) reconcile(name string) {
	h.t.Helper()
	if _, err := h.r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Namespace: testNS, Name: name}}); err != nil {
		h.t.Fatalf("%s: %v", name, err)
	}
}

// fails reconciles the object once, which must fail and say want.
func (h *harness) fails(name, want string) {
	h.t.Helper()
	_, err := h.r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Namespace: testNS, Name: name}})
	if status := fmt.Sprint(h.get(name).Object["status"]); err == nil || !strings.Contains(status, want) {
		h.t.Errorf("%s: the status does not say %q (%v): %s", h.kind.Kind, want, err, status)
	}
}

func (h *harness) bodies() string { return strings.Join(h.sent, "\n") }
