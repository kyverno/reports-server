package api

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	reportsv1 "github.com/kyverno/kyverno/api/reports/v1"
	"github.com/kyverno/reports-server/pkg/utils"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apiserver/pkg/endpoints/handlers/responsewriters"
	"k8s.io/apiserver/pkg/endpoints/request"
	"k8s.io/apiserver/pkg/registry/rest"
	openreportsv1alpha1 "openreports.io/apis/openreports.io/v1alpha1"
	"sigs.k8s.io/wg-policy-prototypes/policy-report/pkg/api/wgpolicyk8s.io/v1alpha2"
)

// createErrStore is a namespaced store whose Create fails with a fixed error.
// It stands in for a backend that is briefly unavailable (Postgres never
// returns AlreadyExists on Create because it upserts, so the only Create error
// the Postgres path produces is a genuine failure).
type createErrStore[T metav1.Object] struct {
	createErr error
}

func (s createErrStore[T]) Get(ctx context.Context, name, ns string) (T, error) {
	var zero T
	return zero, errors.NewNotFound(schema.GroupResource{}, name)
}
func (s createErrStore[T]) List(ctx context.Context, ns string) ([]T, error) { return nil, nil }
func (s createErrStore[T]) Create(ctx context.Context, obj T) error          { return s.createErr }
func (s createErrStore[T]) Update(ctx context.Context, obj T) error          { return nil }
func (s createErrStore[T]) Delete(ctx context.Context, name, ns string) error { return nil }
func (s createErrStore[T]) Count(ctx context.Context) (int, error)           { return 0, nil }
func (s createErrStore[T]) UseResourceVersion() string                       { return "1" }
func (s createErrStore[T]) SetResourceVersion(string) error                  { return nil }

// A storage failure on Create must not be reported to the client as a 409
// AlreadyExists: that tells a controller the object already exists when the
// write actually failed, so it never retries and the report goes missing. A
// genuine conflict from the store must still surface as AlreadyExists.
func TestCreateStorageFailureIsNotAlreadyExists(t *testing.T) {
	ctx := request.WithNamespace(context.Background(), "default")
	validate := func(ctx context.Context, obj runtime.Object) error { return nil }
	meta := func() metav1.ObjectMeta { return metav1.ObjectMeta{Name: "test", Namespace: "default"} }

	tests := []struct {
		name     string
		resource schema.GroupResource
		newStore func(createErr error) rest.Creater
		newObj   func() runtime.Object
	}{
		{
			"policyreport", utils.PolicyReportsGR,
			func(e error) rest.Creater {
				return PolicyReportStore(createErrStore[*v1alpha2.PolicyReport]{createErr: e}).(rest.Creater)
			},
			func() runtime.Object { return &v1alpha2.PolicyReport{ObjectMeta: meta()} },
		},
		{
			"ephemeralreport", utils.EphemeralReportsGR,
			func(e error) rest.Creater {
				return EphemeralReportStore(createErrStore[*reportsv1.EphemeralReport]{createErr: e}).(rest.Creater)
			},
			func() runtime.Object { return &reportsv1.EphemeralReport{ObjectMeta: meta()} },
		},
		{
			"report", utils.OpenreportsReportGR,
			func(e error) rest.Creater {
				return ReportStore(createErrStore[*openreportsv1alpha1.Report]{createErr: e}).(rest.Creater)
			},
			func() runtime.Object { return &openreportsv1alpha1.Report{ObjectMeta: meta()} },
		},
	}

	for _, tt := range tests {
		t.Run(tt.name+"/storage_failure", func(t *testing.T) {
			creater := tt.newStore(fmt.Errorf("storage temporarily unavailable"))
			obj, err := creater.Create(ctx, tt.newObj(), validate, &metav1.CreateOptions{})
			if obj != nil {
				t.Fatalf("expected no object when the store fails, got %v", obj)
			}
			if err == nil {
				t.Fatal("expected an error when the store fails")
			}
			if errors.IsAlreadyExists(err) {
				t.Fatalf("storage failure was reported as AlreadyExists: %v", err)
			}
			if code := responsewriters.ErrorToAPIStatus(err).Code; code != http.StatusInternalServerError {
				t.Fatalf("expected HTTP %d for a storage failure, got %d", http.StatusInternalServerError, code)
			}
		})

		t.Run(tt.name+"/genuine_conflict", func(t *testing.T) {
			creater := tt.newStore(errors.NewAlreadyExists(tt.resource, "test"))
			obj, err := creater.Create(ctx, tt.newObj(), validate, &metav1.CreateOptions{})
			if obj != nil {
				t.Fatalf("expected no object on conflict, got %v", obj)
			}
			if !errors.IsAlreadyExists(err) {
				t.Fatalf("a genuine conflict was not reported as AlreadyExists: %v", err)
			}
			if code := responsewriters.ErrorToAPIStatus(err).Code; code != http.StatusConflict {
				t.Fatalf("expected HTTP %d for a conflict, got %d", http.StatusConflict, code)
			}
		})
	}
}
