/*
Copyright 2026 The gateway-api-openstack Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package httproute

import (
	"errors"
	"reflect"
	"testing"

	discoveryv1 "k8s.io/api/discovery/v1"
	"k8s.io/utils/ptr"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"github.com/gateway-api-openstack/gateway-api-openstack/internal/controller/model"
)

func TestRouteGraphModelPreservesInterleavedPrioritiesAndSharedNodes(t *testing.T) {
	cfg := testConfig()
	_, gateway := providerRouteParentObjects(cfg)
	parent := gatewayv1.ParentReference{Name: gatewayv1.ObjectName(gateway.Name)}
	broad := mapperTestHTTPRoute(gateway.Namespace, "z-broad", parent, "backend")
	broad.UID = "broad-uid"
	broad.Spec.Rules[0].Matches = []gatewayv1.HTTPRouteMatch{{Path: &gatewayv1.HTTPPathMatch{
		Type: ptr.To(gatewayv1.PathMatchPathPrefix), Value: ptr.To("/"),
	}}}
	broad.Spec.Rules = append(broad.Spec.Rules, *broad.Spec.Rules[0].DeepCopy())
	broad.Spec.Rules[1].Matches[0].Path.Value = ptr.To("/api/private")
	specific := broad.DeepCopy()
	specific.Name, specific.UID = "a-specific", "specific-uid"
	specific.Spec.Rules = specific.Spec.Rules[:1]
	specific.Spec.Rules[0].Matches[0].Path.Value = ptr.To("/api")
	service, endpoints, node := validNodePortBackend(gateway.Namespace, "backend")
	reader := &fanoutCountingClient{Client: indexedFakeClientBuilder(testScheme(t), cfg).WithObjects(service, endpoints, node).Build()}
	routes := []gatewayv1.HTTPRoute{*broad, *specific}
	inputs, err := collectRouteModelInputs(t.Context(), reader, gateway, routes)
	if err != nil {
		t.Fatal(err)
	}
	before, err := model.Compile(inputs.input)
	if err != nil {
		t.Fatal(err)
	}
	r := &Reconciler{Config: cfg}
	desired, err := r.buildRouteModelsFromInputs(t.Context(), reader, []*gatewayv1.HTTPRoute{broad, specific}, gateway, inputs)
	if err != nil {
		t.Fatal(err)
	}
	if len(desired) != 2 || desired[broad.UID].Identity.RouteName != broad.Name || desired[specific.UID].Identity.RouteName != specific.Name {
		t.Fatalf("Route models lost their source identity: %#v", desired)
	}
	broadRules, specificRules := desired[broad.UID].Rules, desired[specific.UID].Rules
	if len(broadRules) != 2 || len(specificRules) != 1 || broadRules[1].Matches[0].Priority != 0 ||
		specificRules[0].Matches[0].Priority != 1 || broadRules[0].Matches[0].Priority != 2 {
		t.Fatalf("Route models reset or regrouped global priorities: %#v", desired)
	}
	if reader.gets != 1 || reader.lists != 2 {
		t.Fatalf("reads = %d gets and %d lists, want one Service, EndpointSlice list, and shared Node list", reader.gets, reader.lists)
	}
	if !reflect.DeepEqual(before, inputs.logical) {
		t.Fatal("lowering mutated the complete logical observation")
	}
	reversed, err := r.buildRouteModelsFromInputs(t.Context(), reader, []*gatewayv1.HTTPRoute{specific, broad}, gateway, inputs)
	if err != nil || !reflect.DeepEqual(reversed, desired) {
		t.Fatalf("admission order changed the desired graph: %#v, error=%v", reversed, err)
	}
}

func TestRouteGraphModelRejectsIncompletePlans(t *testing.T) {
	for _, name := range []string{"missing backend", "unsupported filter", "rejected attachment", "replaced Route", "duplicate Route"} {
		t.Run(name, func(t *testing.T) {
			f := newRouteModelInputFixture(t)
			other := f.candidate("z-other")
			switch name {
			case "missing backend":
				other.Spec.Rules[0].BackendRefs[0].Name = "missing"
			case "unsupported filter":
				other.Spec.Rules[0].Filters = []gatewayv1.HTTPRouteFilter{{Type: gatewayv1.HTTPRouteFilterRequestHeaderModifier}}
			case "rejected attachment":
				other.Spec.ParentRefs[0].SectionName = ptr.To(gatewayv1.SectionName("missing"))
			}
			inputs, err := collectRouteModelInputs(t.Context(), f.reader, f.gateway, []gatewayv1.HTTPRoute{*f.route, *other})
			if err != nil {
				t.Fatal(err)
			}
			admitted := []*gatewayv1.HTTPRoute{f.route, other}
			switch name {
			case "replaced Route":
				other.UID = "replacement"
			case "duplicate Route":
				admitted = append(admitted, f.route)
			}
			desired, err := f.reconciler.buildRouteModelsFromInputs(t.Context(), f.reader, admitted, f.gateway, inputs)
			if err == nil || desired != nil {
				t.Fatalf("invalid admitted set produced a partial plan: %#v, error=%v", desired, err)
			}
		})
	}
}

func TestRouteGraphModelFencesEveryAdmittedBackend(t *testing.T) {
	f := newRouteModelInputFixture(t)
	other := f.candidate("z-other")
	other.Spec.Rules[0].BackendRefs[0].Name = "second"
	service := f.service.DeepCopy()
	service.Name, service.UID, service.ResourceVersion = "second", "second-service", ""
	endpoints := f.endpoints.DeepCopy()
	endpoints.Name, endpoints.UID, endpoints.ResourceVersion = "second", "second-slice", ""
	endpoints.Labels[discoveryv1.LabelServiceName] = service.Name
	f.create(t, other, service, endpoints)
	inputs, err := collectRouteModelInputs(t.Context(), f.reader, f.gateway, []gatewayv1.HTTPRoute{*f.route, *other})
	if err != nil {
		t.Fatal(err)
	}
	desired, err := f.reconciler.buildRouteModelsFromInputs(t.Context(), f.reader, []*gatewayv1.HTTPRoute{f.route, other}, f.gateway, inputs)
	if err != nil || len(desired) != 2 {
		t.Fatalf("build admitted models: %#v, error=%v", desired, err)
	}
	if err := inputs.validate(t.Context(), f.reader); err != nil {
		t.Fatalf("unchanged dependencies failed the mutation fence: %v", err)
	}
	if err := f.client.Delete(t.Context(), endpoints); err != nil {
		t.Fatal(err)
	}
	if err := inputs.validate(t.Context(), f.reader); !errors.Is(err, errHTTPRouteChanged) {
		t.Fatalf("second Route dependency passed the mutation fence after deletion: %v", err)
	}
}
