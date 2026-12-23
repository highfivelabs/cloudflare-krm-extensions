// Copyright 2026 High Five Labs
// SPDX-License-Identifier: Apache-2.0

package extensions

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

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
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// The README's upgrade step for a ClientCertificate made when that kind
// called /certificates: an OriginCaCertificate with adopt-id takes the
// certificate over. It issues no new one, and its deletion revokes that one.
func TestOriginCaCertificateTakesOverByID(t *testing.T) {
	f, err := descriptor.Parse(Types)
	if err != nil {
		t.Fatal(err)
	}
	var k *descriptor.Kind
	for i := range f.Kinds {
		if f.Kinds[i].Kind == "OriginCaCertificate" {
			k = &f.Kinds[i]
		}
	}
	if k == nil {
		t.Fatal("no kind OriginCaCertificate")
	}
	var writes []string
	api := apifake.New(f)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet {
			writes = append(writes, req.Method+" "+req.URL.Path)
		}
		api.ServeHTTP(w, req)
	}))
	defer srv.Close()

	const ns = "default"
	mapper := meta.NewDefaultRESTMapper(nil)
	mapper.Add(k.GVK(), meta.RESTScopeNamespace)
	mapper.Add(f.ConnectionGVK(), meta.RESTScopeNamespace)
	mapper.Add(corev1.SchemeGroupVersion.WithKind("Secret"), meta.RESTScopeNamespace)
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	creds := map[string][]byte{}
	for _, key := range Vendor.CredentialKeys {
		creds[key] = []byte("test-" + key)
	}
	conn := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{
		"baseURL": srv.URL, "secretRef": map[string]any{"name": "creds"}}}}
	conn.SetGroupVersionKind(f.ConnectionGVK())
	conn.SetNamespace(ns)
	conn.SetName("default")
	object := func(name string) *unstructured.Unstructured {
		o := &unstructured.Unstructured{Object: map[string]any{"spec": runtime.DeepCopyJSONValue(map[string]any(k.Sample))}}
		o.SetGroupVersionKind(k.GVK())
		o.SetNamespace(ns)
		o.SetName(name)
		return o
	}
	first := object("first")
	c := fake.NewClientBuilder().WithScheme(scheme).WithRESTMapper(mapper).WithStatusSubresource(first).
		WithObjects(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "creds"}, Data: creds}, conn, first).Build()
	r := &reconciler.Reconciler{Client: c, Kind: k, Vendor: Vendor, Connection: f.ConnectionGVK(), Kinds: reconciler.KindsByName(f)}
	ctx := context.Background()
	sync := func(name string) (id, ready, message string) {
		t.Helper()
		key := types.NamespacedName{Namespace: ns, Name: name}
		if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key}); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got := object(name)
		if err := c.Get(ctx, key, got); err != nil {
			t.Fatal(err)
		}
		id, _, _ = unstructured.NestedString(got.Object, "status", "id")
		conds, _, _ := unstructured.NestedSlice(got.Object, "status", "conditions")
		if len(conds) > 0 {
			ready, _ = conds[0].(map[string]any)["status"].(string)
			message, _ = conds[0].(map[string]any)["message"].(string)
		}
		return id, ready, message
	}
	made, _, _ := sync("first")
	if made == "" || len(writes) != 1 {
		t.Fatalf("made %q with %v", made, writes)
	}

	next := object("next")
	// No read answers the CSR, so nothing could show that it is the same one.
	unstructured.RemoveNestedField(next.Object, "spec", "csr")
	next.SetAnnotations(map[string]string{reconciler.AnnAdoptID: made})
	if err := c.Create(ctx, next); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if id, ready, msg := sync("next"); id != made || ready != "True" {
			t.Fatalf("took over %q, want %q; Ready %s: %s", id, made, ready, msg)
		}
	}
	if len(writes) != 1 {
		t.Fatalf("taking it over wrote %v", writes[1:])
	}
	if err := c.Delete(ctx, next); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Namespace: ns, Name: "next"}}); err != nil {
		t.Fatal(err)
	}
	if len(writes) != 2 || writes[1] != "DELETE /certificates/"+made {
		t.Fatalf("deleting it wrote %v", writes[1:])
	}
}
