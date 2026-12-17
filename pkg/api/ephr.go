package api

import (
	"context"
	"fmt"
	"slices"
	"strconv"

	reportsv1 "github.com/kyverno/kyverno/api/reports/v1"
	storageapi "github.com/kyverno/reports-server/pkg/storage/api"
	"github.com/kyverno/reports-server/pkg/utils"
	errorpkg "github.com/pkg/errors"
	"k8s.io/apimachinery/pkg/api/errors"
	metainternalversion "k8s.io/apimachinery/pkg/apis/meta/internalversion"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	metav1beta1 "k8s.io/apimachinery/pkg/apis/meta/v1beta1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/uuid"
	"k8s.io/apimachinery/pkg/watch"
	genericapirequest "k8s.io/apiserver/pkg/endpoints/request"
	"k8s.io/apiserver/pkg/registry/rest"
	"k8s.io/klog/v2"
)

type ephrStore struct {
	broadcaster *watch.Broadcaster
	store       storageapi.GenericIface[*reportsv1.EphemeralReport]
}

func EphemeralReportStore(store storageapi.GenericIface[*reportsv1.EphemeralReport]) API {
	broadcaster := watch.NewBroadcaster(1000, watch.WaitIfChannelFull)

	return &ephrStore{
		broadcaster: broadcaster,
		store:       store,
	}
}

func (p *ephrStore) New() runtime.Object {
	return &reportsv1.EphemeralReport{}
}

func (p *ephrStore) Destroy() {
}

func (p *ephrStore) Kind() string {
	return "EphemeralReport"
}

func (p *ephrStore) NewList() runtime.Object {
	return &reportsv1.EphemeralReportList{}
}

func (p *ephrStore) List(ctx context.Context, options *metainternalversion.ListOptions) (runtime.Object, error) {
	var labelSelector labels.Selector
	if options != nil {
		if options.LabelSelector != nil {
			labelSelector = options.LabelSelector
		}
	}
	namespace := genericapirequest.NamespaceValue(ctx)

	klog.Infof("listing ephemeral reports for namespace=%s", namespace)
	list, err := p.listEphr(ctx, namespace)
	if err != nil {
		return nil, errors.NewBadRequest("failed to list resource ephemeralreport")
	}

	ephrList := &reportsv1.EphemeralReportList{
		Items:    make([]reportsv1.EphemeralReport, 0),
		ListMeta: metav1.ListMeta{},
	}
	var desiredRv uint64
	if len(options.ResourceVersion) == 0 {
		desiredRv = 1
	} else {
		desiredRv, err = strconv.ParseUint(options.ResourceVersion, 10, 64)
		if err != nil {
			return nil, err
		}
	}
	var resourceVersion uint64
	resourceVersion = 1
	for _, ephr := range list.Items {
		allow, rv, err := allowObjectListWatch(ephr.ObjectMeta, labelSelector, desiredRv, options.ResourceVersionMatch)
		if err != nil {
			return nil, err
		}
		if rv > resourceVersion {
			resourceVersion = rv
		}
		if allow {
			ephrList.Items = append(ephrList.Items, ephr)
		}
	}
	ephrList.ListMeta.ResourceVersion = strconv.FormatUint(resourceVersion, 10)
	klog.Infof("filtered list found length: %d", len(ephrList.Items))
	return ephrList, nil
}

func (p *ephrStore) Get(ctx context.Context, name string, options *metav1.GetOptions) (runtime.Object, error) {
	namespace := genericapirequest.NamespaceValue(ctx)

	klog.Infof("getting ephemeral reports name=%s namespace=%s", name, namespace)
	report, err := p.getEphr(ctx, name, namespace)
	if err != nil || report == nil {
		return nil, errors.NewNotFound(utils.EphemeralReportsGR, name)
	}
	return report, nil
}

func (p *ephrStore) Create(ctx context.Context, obj runtime.Object, createValidation rest.ValidateObjectFunc, options *metav1.CreateOptions) (runtime.Object, error) {
	isDryRun := slices.Contains(options.DryRun, "All")

	err := createValidation(ctx, obj)
	if err != nil {
		switch options.FieldValidation {
		case "Ignore":
		case "Warn":
		case "Strict":
			return nil, err
		}
	}

	ephr, ok := obj.(*reportsv1.EphemeralReport)
	if !ok {
		return nil, errors.NewBadRequest("failed to validate ephemeral report")
	}
	if ephr.Name == "" {
		if ephr.GenerateName == "" {
			return nil, errors.NewConflict(utils.EphemeralReportsGR, ephr.Name, fmt.Errorf("name and generate name not provided"))
		}
		ephr.Name = nameGenerator.GenerateName(ephr.GenerateName)
	}

	namespace := genericapirequest.NamespaceValue(ctx)

	if len(ephr.Namespace) == 0 {
		ephr.Namespace = namespace
	}

	ephr.Annotations = labelReports(ephr.Annotations)
	ephr.Generation = 1
	klog.Infof("creating ephemeral reports name=%s namespace=%s", ephr.Name, ephr.Namespace)
	if !isDryRun {
		r, err := p.createEphr(ctx, ephr)
		if err != nil {
			return nil, errors.NewAlreadyExists(utils.EphemeralReportsGR, ephr.Name)
		}
		if err := p.broadcaster.Action(watch.Added, r); err != nil {
			klog.ErrorS(err, "failed to broadcast event")
		}
	}

	return obj, nil
}

func (p *ephrStore) Update(ctx context.Context, name string, objInfo rest.UpdatedObjectInfo, createValidation rest.ValidateObjectFunc, updateValidation rest.ValidateObjectUpdateFunc, forceAllowCreate bool, options *metav1.UpdateOptions) (runtime.Object, bool, error) {
	isDryRun := slices.Contains(options.DryRun, "All")
	namespace := genericapirequest.NamespaceValue(ctx)

	oldObj, err := p.getEphr(ctx, name, namespace)
	if err != nil && !forceAllowCreate {
		if errors.IsNotFound(err) {
			return nil, false, errors.NewNotFound(utils.EphemeralReportsGR, name)
		}
		return nil, false, err
	}

	updatedObject, err := objInfo.UpdatedObject(ctx, oldObj)
	if err != nil && !forceAllowCreate {
		return nil, false, err
	}
	ephr := updatedObject.(*reportsv1.EphemeralReport)

	if forceAllowCreate {
		r, err := p.updateEphr(ctx, ephr, oldObj)
		if err != nil {
			klog.ErrorS(err, "failed to update resource")
		}
		if err := p.broadcaster.Action(watch.Modified, r); err != nil {
			klog.ErrorS(err, "failed to broadcast event")
		}
		return updatedObject, true, nil
	}

	err = updateValidation(ctx, updatedObject, oldObj)
	if err != nil {
		switch options.FieldValidation {
		case "Ignore":
		case "Warn":
		case "Strict":
			return nil, false, err
		}
	}

	ephr, ok := updatedObject.(*reportsv1.EphemeralReport)
	if !ok {
		return nil, false, errors.NewBadRequest("failed to validate ephemeral report")
	}

	if len(ephr.Namespace) == 0 {
		ephr.Namespace = namespace
	}

	ephr.Annotations = labelReports(ephr.Annotations)
	ephr.Generation += 1
	klog.Infof("updating ephemeral reports name=%s namespace=%s", ephr.Name, ephr.Namespace)
	if !isDryRun {
		r, err := p.updateEphr(ctx, ephr, oldObj)
		if err != nil {
			return nil, false, errors.NewBadRequest(fmt.Sprintf("cannot create ephemeral report: %s", err.Error()))
		}
		if err := p.broadcaster.Action(watch.Modified, r); err != nil {
			klog.ErrorS(err, "failed to broadcast event")
		}
	}

	return updatedObject, true, nil
}

func (p *ephrStore) Delete(ctx context.Context, name string, deleteValidation rest.ValidateObjectFunc, options *metav1.DeleteOptions) (runtime.Object, bool, error) {
	isDryRun := slices.Contains(options.DryRun, "All")
	namespace := genericapirequest.NamespaceValue(ctx)

	ephr, err := p.getEphr(ctx, name, namespace)
	if err != nil {
		klog.ErrorS(err, "Failed to find ephrs", "name", name, "namespace", klog.KRef("", namespace))
		return nil, false, errors.NewNotFound(utils.EphemeralReportsGR, name)
	}

	err = deleteValidation(ctx, ephr)
	if err != nil {
		klog.ErrorS(err, "invalid resource", "name", name, "namespace", klog.KRef("", namespace))
		return nil, false, errors.NewBadRequest(fmt.Sprintf("invalid resource: %s", err.Error()))
	}

	klog.Infof("deleting ephemeral reports name=%s namespace=%s", ephr.Name, ephr.Namespace)
	if !isDryRun {
		err = p.deleteEphr(ctx, ephr)
		if err != nil {
			klog.ErrorS(err, "failed to delete ephr", "name", name, "namespace", klog.KRef("", namespace))
			return nil, false, errors.NewBadRequest(fmt.Sprintf("failed to delete ephemeralreport: %s", err.Error()))
		}
		if err := p.broadcaster.Action(watch.Deleted, ephr); err != nil {
			klog.ErrorS(err, "failed to broadcast event")
		}
	}

	return ephr, true, nil
}

func (p *ephrStore) DeleteCollection(ctx context.Context, deleteValidation rest.ValidateObjectFunc, options *metav1.DeleteOptions, listOptions *metainternalversion.ListOptions) (runtime.Object, error) {
	isDryRun := slices.Contains(options.DryRun, "All")
	namespace := genericapirequest.NamespaceValue(ctx)

	obj, err := p.List(ctx, listOptions)
	if err != nil {
		klog.ErrorS(err, "Failed to find ephrs", "namespace", klog.KRef("", namespace))
		return nil, errors.NewBadRequest("Failed to find ephemeral reports")
	}

	ephrList, ok := obj.(*reportsv1.EphemeralReportList)
	if !ok {
		klog.ErrorS(err, "Failed to parse ephrs", "namespace", klog.KRef("", namespace))
		return nil, errors.NewBadRequest("Failed to parse ephemeral reports")
	}

	if !isDryRun {
		for _, ephr := range ephrList.Items {
			_, isDeleted, err := p.Delete(ctx, ephr.GetName(), deleteValidation, options)
			if !isDeleted {
				klog.ErrorS(err, "Failed to delete ephr", "name", ephr.GetName(), "namespace", klog.KRef("", namespace))
				return nil, errors.NewBadRequest(fmt.Sprintf("Failed to delete ephemeral report: %s/%s", ephr.Namespace, ephr.GetName()))
			}
		}
	}
	return ephrList, nil
}

func (p *ephrStore) Watch(ctx context.Context, options *metainternalversion.ListOptions) (watch.Interface, error) {
	klog.Infof("watching ephemeral reports rv=%s", options.ResourceVersion)
	watchList := sendInitialEvents(options)
	if !watchList {
		switch options.ResourceVersion {
		case "", "0":
			return p.broadcaster.Watch()
		default:
			break
		}
	}
	items, err := p.List(ctx, options)
	if err != nil {
		return nil, err
	}
	list, ok := items.(*reportsv1.EphemeralReportList)
	if !ok {
		return nil, fmt.Errorf("failed to convert runtime object into ephemeral report list")
	}
	events := make([]watch.Event, len(list.Items))
	for i, pol := range list.Items {
		report := pol.DeepCopy()
		events[i] = watch.Event{
			Type:   watch.Added,
			Object: report,
		}
	}
	if watchList {
		events = append(events, initialEventsEndBookmark(events, list.ResourceVersion, &reportsv1.EphemeralReport{}))
	}
	return p.broadcaster.WatchWithPrefix(events)
}

func (p *ephrStore) ConvertToTable(ctx context.Context, object runtime.Object, tableOptions runtime.Object) (*metav1beta1.Table, error) {
	var table metav1beta1.Table

	switch t := object.(type) {
	case *reportsv1.EphemeralReport:
		table.ResourceVersion = t.ResourceVersion
		table.SelfLink = t.SelfLink //nolint:staticcheck // keep deprecated field to be backward compatible
		addEphemeralReportToTable(&table, *t)
	case *reportsv1.EphemeralReportList:
		table.ResourceVersion = t.ResourceVersion
		table.SelfLink = t.SelfLink //nolint:staticcheck // keep deprecated field to be backward compatible
		table.Continue = t.Continue
		addEphemeralReportToTable(&table, t.Items...)
	default:
	}

	return &table, nil
}

func (p *ephrStore) NamespaceScoped() bool {
	return true
}

func (p *ephrStore) GetSingularName() string {
	return "ephemeralreport"
}

func (p *ephrStore) ShortNames() []string {
	return []string{"ephr"}
}

func (p *ephrStore) getEphr(ctx context.Context, name, namespace string) (*reportsv1.EphemeralReport, error) {
	val, err := p.store.Get(ctx, name, namespace)
	if err != nil {
		return nil, errorpkg.Wrapf(err, "could not find ephemeral report in store")
	}
	return val, nil
}

func (p *ephrStore) listEphr(ctx context.Context, namespace string) (*reportsv1.EphemeralReportList, error) {
	valList, err := p.store.List(ctx, namespace)
	if err != nil {
		return nil, errorpkg.Wrapf(err, "could not find ephemeral report in store")
	}

	reportList := &reportsv1.EphemeralReportList{
		Items: make([]reportsv1.EphemeralReport, 0, len(valList)),
	}
	for _, v := range valList {
		reportList.Items = append(reportList.Items, *v.DeepCopy())
	}

	klog.Infof("value found of length:%d", len(reportList.Items))
	return reportList, nil
}

func (p *ephrStore) createEphr(ctx context.Context, report *reportsv1.EphemeralReport) (*reportsv1.EphemeralReport, error) {
	report.ResourceVersion = p.store.UseResourceVersion()
	report.UID = uuid.NewUUID()
	report.CreationTimestamp = metav1.Now()
	return report, p.store.Create(ctx, report)
}

func (p *ephrStore) updateEphr(ctx context.Context, report *reportsv1.EphemeralReport, _ *reportsv1.EphemeralReport) (*reportsv1.EphemeralReport, error) {
	report.ResourceVersion = p.store.UseResourceVersion()
	return report, p.store.Update(ctx, report)
}

func (p *ephrStore) deleteEphr(ctx context.Context, report *reportsv1.EphemeralReport) error {
	return p.store.Delete(ctx, report.Name, report.Namespace)
}
