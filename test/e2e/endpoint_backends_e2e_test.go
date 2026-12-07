//go:build e2e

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

package e2e

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/netip"
	"slices"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	configv1alpha1 "github.com/gateway-api-openstack/gateway-api-openstack/api/v1alpha1"
	"github.com/gateway-api-openstack/gateway-api-openstack/internal/audit"
	"github.com/gateway-api-openstack/gateway-api-openstack/internal/controller"
	"github.com/gophercloud/gophercloud/v2/openstack/loadbalancer/v2/pools"
)

// The operator supplies the forward and return network paths for the backend Pods.
func (s *openStackSuite) verifyEndpointBackends(ctx context.Context) error {
	if s.config.BackendMemberMode != configv1alpha1.MemberModeEndpoint {
		return fmt.Errorf("Endpoint backend checks require Endpoint member mode")
	}
	var route gatewayv1.HTTPRoute
	key := client.ObjectKey{Namespace: s.config.Namespace, Name: routeName}
	if err := s.client.Get(ctx, key, &route); err != nil {
		return err
	}
	original := route.Spec.DeepCopy()
	before, err := s.readOwnershipAudit(ctx, false)
	if err != nil {
		return err
	}
	endpoints, err := s.verifyEndpointPodReplacement(ctx, before)
	if err != nil {
		return fmt.Errorf("verify Pod replacement and named target port: %w", err)
	}
	for _, manual := range []bool{false, true} {
		service := s.backendService()
		service.Name = "headless-backend"
		service.Spec.ClusterIP = corev1.ClusterIPNone
		if manual {
			service.Name = "manual-backend"
			service.Spec.Selector = nil
			service.Spec.ClusterIP = ""
		}
		if err := s.client.Create(ctx, service); err != nil {
			return err
		}
		var manualSlice *discoveryv1.EndpointSlice
		if manual {
			manualSlice = endpointSliceForService(service, endpoints, s.config.RunID)
			if err := s.client.Create(ctx, manualSlice); err != nil {
				return err
			}
		}
		route.Spec.Rules[0].BackendRefs[0].Name = gatewayv1.ObjectName(service.Name)
		if err := s.patchRoutingRoute(ctx, key, s.routeUID, route.Spec); err != nil {
			return err
		}
		if err := s.waitForHTTPRoute(ctx); err != nil {
			return err
		}
		if err := s.verifyExternalTraffic(ctx); err != nil {
			return err
		}
		if err := s.waitEndpointMemberCount(ctx, len(endpoints)); err != nil {
			return err
		}
		if manual {
			if err := s.verifyEndpointDraining(ctx, manualSlice, endpoints); err != nil {
				return err
			}
		}
		if err := s.patchRoutingRoute(ctx, key, s.routeUID, *original); err != nil {
			return err
		}
		route.Spec = *original.DeepCopy()
		if err := s.waitForHTTPRoute(ctx); err != nil {
			return err
		}
		if err := s.verifyExternalTraffic(ctx); err != nil {
			return err
		}
		if manualSlice != nil {
			uid := manualSlice.UID
			if err := s.deleteMarkedAndWait(ctx, manualSlice, &uid); err != nil {
				return err
			}
		}
		uid := service.UID
		if err := s.deleteMarkedAndWait(ctx, service, &uid); err != nil {
			return err
		}
	}
	if err := s.verifyRoutingParentsUnchanged(ctx, before); err != nil {
		return err
	}
	return s.verifyActiveOwnershipInventoryAudit(ctx)
}

// Replace one Pod from the run-owned Deployment without changing its replica count.
func (s *openStackSuite) verifyEndpointPodReplacement(ctx context.Context, before audit.Report) ([]discoveryv1.Endpoint, error) {
	initial, err := membershipFromAudit(before, int(s.config.BackendReplicas))
	if err != nil {
		return nil, err
	}
	endpoints, err := s.ownedBackendEndpoints(ctx)
	if err != nil {
		return nil, err
	}
	old := endpoints[0]
	members := make([]endpointMemberObservation, len(endpoints))
	for i, endpoint := range endpoints {
		member, err := s.readEndpointMember(ctx, before, endpoint.Addresses[0])
		if err != nil {
			return nil, err
		}
		if member.member.Weight <= 0 {
			return nil, fmt.Errorf("ready Pod member has no forwarding weight")
		}
		members[i] = member
	}
	retired := members[0]
	pod, err := s.ownedEndpointPod(ctx, old)
	if err != nil {
		return nil, err
	}
	if !podReady(pod) || pod.ResourceVersion == "" {
		return nil, fmt.Errorf("backend Pod changed before replacement")
	}
	if err := s.client.Delete(ctx, pod, client.Preconditions{UID: &pod.UID, ResourceVersion: &pod.ResourceVersion}); err != nil {
		return nil, fmt.Errorf("delete run-owned backend Pod: %w", err)
	}

	var replacement *discoveryv1.Endpoint
	var current []discoveryv1.Endpoint
	err = wait.PollUntilContextCancel(ctx, s.config.PollInterval, true, func(ctx context.Context) (bool, error) {
		current, err = s.ownedBackendEndpoints(ctx)
		if errors.Is(err, errEndpointPodsPending) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		replacement, err = replacementEndpoint(endpoints, current, old)
		return replacement != nil, err
	})
	if err != nil {
		return nil, err
	}

	retained := maps.Clone(initial.members)
	delete(retained, retired.member.ID)
	var after audit.Report
	err = waitForOwnershipInventory(ctx, s.config.PollInterval, func(ctx context.Context) error {
		report, err := s.readOwnershipAudit(ctx, false)
		if err != nil {
			return err
		}
		inventory, err := membershipFromAudit(report, len(endpoints))
		if err != nil {
			return err
		}
		if _, found := inventory.members[retired.member.ID]; found || !membershipTransitionMatches(initial, inventory, retained) {
			return errInventoryPending
		}
		after = report
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, survivor := range members[1:] {
		if err := s.waitEndpointMemberWeight(ctx, survivor, survivor.member.Weight); err != nil {
			return nil, fmt.Errorf("verify surviving Pod member: %w", err)
		}
	}
	member, err := s.readEndpointMember(ctx, after, replacement.Addresses[0])
	if err != nil {
		return nil, err
	}
	if member.member.Weight <= 0 {
		return nil, fmt.Errorf("replacement Pod member has no forwarding weight")
	}
	if err := s.waitEndpointMemberWeight(ctx, member, member.member.Weight); err != nil {
		return nil, err
	}
	address, err := s.gatewayAddress(ctx)
	if err != nil {
		return nil, err
	}
	// A successful echo could come from the surviving member on every request.
	probe := httpMappingProbe{port: listenerPort, hostname: s.hostname, path: "/hostname"}
	err = wait.PollUntilContextCancel(ctx, s.config.PollInterval, true, func(ctx context.Context) (bool, error) {
		response, err := s.requestHTTPMapping(ctx, address, probe)
		return err == nil && response.status == http.StatusOK && strings.TrimSpace(response.body) == replacement.TargetRef.Name, nil
	})
	if err != nil {
		return nil, fmt.Errorf("wait for VIP response from the replacement Pod: %w", err)
	}
	return current, nil
}

var errEndpointPodsPending = errors.New("backend Pods have not converged")

// The input snapshots contain distinct, validated Pod addresses and references.
func replacementEndpoint(before, after []discoveryv1.Endpoint, retired discoveryv1.Endpoint) (*discoveryv1.Endpoint, error) {
	previous := make(map[string]types.UID, len(before))
	for _, endpoint := range before {
		previous[endpoint.Addresses[0]] = endpoint.TargetRef.UID
	}
	var replacement *discoveryv1.Endpoint
	for i := range after {
		endpoint := &after[i]
		address := endpoint.Addresses[0]
		if endpoint.TargetRef.UID == retired.TargetRef.UID {
			return nil, nil
		}
		if uid, known := previous[address]; known {
			if uid != endpoint.TargetRef.UID {
				return nil, fmt.Errorf("replacement reused a previous Pod address")
			}
			continue
		}
		for _, uid := range previous {
			if uid == endpoint.TargetRef.UID {
				return nil, fmt.Errorf("existing backend Pod changed its address")
			}
		}
		if replacement != nil {
			return nil, fmt.Errorf("multiple backend Pods changed during replacement")
		}
		replacement = endpoint
	}
	return replacement, nil
}

// verifyEndpointDraining follows ADR 0007: keep a serving terminating member at
// weight zero, remove it after serving stops, then restore the ready endpoint.
func (s *openStackSuite) verifyEndpointDraining(ctx context.Context, endpointSlice *discoveryv1.EndpointSlice, endpoints []discoveryv1.Endpoint) error {
	initialReport, err := s.readOwnershipAudit(ctx, false)
	if err != nil {
		return err
	}
	initial, err := membershipFromAudit(initialReport, len(endpoints))
	if err != nil {
		return err
	}
	var member endpointMemberObservation
	for index, endpoint := range endpoints {
		observed, err := s.readEndpointMember(ctx, initialReport, endpoint.Addresses[0])
		if err != nil {
			return err
		}
		if observed.member.Weight <= 0 {
			return fmt.Errorf("ready endpoint does not have a member with positive weight")
		}
		if err := s.waitEndpointMemberWeight(ctx, observed, observed.member.Weight); err != nil {
			return err
		}
		if index == 0 {
			member = observed
		}
	}

	base := endpointSlice.DeepCopy()
	endpointSlice.Endpoints[0].Conditions = discoveryv1.EndpointConditions{Ready: ptr.To(false), Serving: ptr.To(true), Terminating: ptr.To(true)}
	if err := s.client.Patch(ctx, endpointSlice, controller.OptimisticMergeFrom(base)); err != nil {
		return err
	}
	if err := s.waitEndpointMemberWeight(ctx, member, 0); err != nil {
		return err
	}
	if _, err := s.waitForMembershipInventory(ctx, len(endpoints), initial, initial.members); err != nil {
		return err
	}
	if len(endpoints) > 1 {
		if err := s.verifyExternalTraffic(ctx); err != nil {
			return err
		}
	}

	base = endpointSlice.DeepCopy()
	endpointSlice.Endpoints[0].Conditions.Serving = ptr.To(false)
	if err := s.client.Patch(ctx, endpointSlice, controller.OptimisticMergeFrom(base)); err != nil {
		return err
	}
	retained := maps.Clone(initial.members)
	delete(retained, member.member.ID)
	if _, err := s.waitForMembershipInventory(ctx, len(endpoints)-1, initial, retained); err != nil {
		return err
	}
	if len(endpoints) > 1 {
		if err := s.verifyExternalTraffic(ctx); err != nil {
			return err
		}
	}

	base = endpointSlice.DeepCopy()
	endpointSlice.Endpoints = cloneEndpoints(endpoints)
	if err := s.client.Patch(ctx, endpointSlice, controller.OptimisticMergeFrom(base)); err != nil {
		return err
	}
	if _, err := s.waitForMembershipInventory(ctx, len(endpoints), initial, retained); err != nil {
		return err
	}
	restoredReport, err := s.readOwnershipAudit(ctx, false)
	if err != nil {
		return err
	}
	restored, err := s.readEndpointMember(ctx, restoredReport, member.member.Address)
	if err != nil {
		return err
	}
	if err := s.waitEndpointMemberWeight(ctx, restored, member.member.Weight); err != nil {
		return err
	}
	return s.verifyExternalTraffic(ctx)
}

type endpointMemberObservation struct {
	poolID string
	member pools.Member
}

// readEndpointMember reads only the members identified by the ownership audit.
// Addresses and weights remain local observations, outside the audit report.
func (s *openStackSuite) readEndpointMember(ctx context.Context, report audit.Report, address string) (endpointMemberObservation, error) {
	clients, err := s.networkClients(ctx)
	if err != nil {
		return endpointMemberObservation{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, cloudObservationTimeout)
	defer cancel()
	var found endpointMemberObservation
	for _, resource := range report.Resources {
		if resource.Service != "Octavia" || resource.Type != "Member" {
			continue
		}
		if resource.Disposition != audit.DispositionMatched || resource.ID == "" || resource.ParentID == "" {
			return endpointMemberObservation{}, fmt.Errorf("endpoint member lacks a matched ownership identity")
		}
		member, err := pools.GetMember(ctx, clients.LoadBalancer, resource.ParentID, resource.ID).Extract()
		if err != nil {
			return endpointMemberObservation{}, fmt.Errorf("read audited endpoint member: %w", err)
		}
		if member == nil || member.ID != resource.ID || member.ProjectID != s.config.Project.ExpectedProjectID || member.PoolID != "" && member.PoolID != resource.ParentID {
			return endpointMemberObservation{}, fmt.Errorf("endpoint member differs from its audited identity")
		}
		if member.Address != address || member.ProtocolPort != backendPort {
			continue
		}
		if found.member.ID != "" {
			return endpointMemberObservation{}, fmt.Errorf("ownership inventory contains duplicate endpoint members")
		}
		found = endpointMemberObservation{poolID: resource.ParentID, member: *member}
	}
	if found.member.ID == "" {
		return endpointMemberObservation{}, fmt.Errorf("ownership inventory lacks the expected endpoint member")
	}
	return found, nil
}

func (s *openStackSuite) waitEndpointMemberWeight(ctx context.Context, expected endpointMemberObservation, weight int) error {
	clients, err := s.networkClients(ctx)
	if err != nil {
		return err
	}
	return wait.PollUntilContextCancel(ctx, s.config.PollInterval, true, func(ctx context.Context) (bool, error) {
		ctx, cancel := context.WithTimeout(ctx, cloudObservationTimeout)
		defer cancel()
		member, err := pools.GetMember(ctx, clients.LoadBalancer, expected.poolID, expected.member.ID).Extract()
		if err != nil {
			return false, fmt.Errorf("observe endpoint member weight: %w", err)
		}
		if member == nil || member.ID != expected.member.ID || member.ProjectID != expected.member.ProjectID ||
			member.PoolID != "" && member.PoolID != expected.poolID || member.Address != expected.member.Address ||
			member.ProtocolPort != expected.member.ProtocolPort || member.SubnetID != expected.member.SubnetID {
			return false, fmt.Errorf("endpoint member identity changed while waiting for its weight")
		}
		// Positive-weight members must pass the HTTP health monitor. A draining
		// member can report DRAINING once Octavia applies its zero weight.
		return member.Weight == weight && member.AdminStateUp && member.ProvisioningStatus == "ACTIVE" &&
			(weight == 0 || member.OperatingStatus == "ONLINE"), nil
	})
}

func endpointSliceForService(service *corev1.Service, endpoints []discoveryv1.Endpoint, runID string) *discoveryv1.EndpointSlice {
	return &discoveryv1.EndpointSlice{
		ObjectMeta:  metav1.ObjectMeta{Namespace: service.Namespace, Name: service.Name, Annotations: map[string]string{runAnnotation: runID}, Labels: map[string]string{discoveryv1.LabelServiceName: service.Name, discoveryv1.LabelManagedBy: "gateway-api-openstack-e2e"}},
		AddressType: discoveryv1.AddressTypeIPv4,
		Ports:       []discoveryv1.EndpointPort{{Name: ptr.To("http"), Protocol: ptr.To(corev1.ProtocolTCP), Port: ptr.To(int32(backendPort))}},
		Endpoints:   cloneEndpoints(endpoints),
	}
}

func cloneEndpoints(endpoints []discoveryv1.Endpoint) []discoveryv1.Endpoint {
	cloned := make([]discoveryv1.Endpoint, len(endpoints))
	for i := range endpoints {
		endpoints[i].DeepCopyInto(&cloned[i])
	}
	return cloned
}

func (s *openStackSuite) ownedBackendEndpoints(ctx context.Context) ([]discoveryv1.Endpoint, error) {
	var service corev1.Service
	if err := s.client.Get(ctx, client.ObjectKey{Namespace: s.config.Namespace, Name: backendName}, &service); err != nil {
		return nil, err
	}
	if service.UID != s.backendServiceUID || service.Annotations[runAnnotation] != s.config.RunID {
		return nil, fmt.Errorf("backend Service identity changed")
	}
	var items discoveryv1.EndpointSliceList
	if len(service.Spec.Ports) != 1 || service.Spec.Ports[0].TargetPort != intstr.FromString("http") || service.Spec.Ports[0].Port != listenerPort {
		return nil, fmt.Errorf("backend Service no longer has the expected named target port")
	}
	if err := s.client.List(ctx, &items, client.InNamespace(s.config.Namespace), client.MatchingLabels{discoveryv1.LabelServiceName: backendName}); err != nil {
		return nil, err
	}
	endpoints := []discoveryv1.Endpoint{}
	seen := map[string]bool{}
	for _, slice := range items.Items {
		owner := metav1.GetControllerOf(&slice)
		if owner == nil || owner.Kind != "Service" || owner.UID != service.UID || slice.AddressType != discoveryv1.AddressTypeIPv4 {
			return nil, fmt.Errorf("backend EndpointSlice lacks the expected IPv4 Service ownership")
		}
		if len(slice.Endpoints) > 0 && (len(slice.Ports) != 1 || ptr.Deref(slice.Ports[0].Name, "") != service.Spec.Ports[0].Name || ptr.Deref(slice.Ports[0].Port, 0) != backendPort || ptr.Deref(slice.Ports[0].Protocol, corev1.ProtocolTCP) != corev1.ProtocolTCP) {
			return nil, fmt.Errorf("backend EndpointSlice does not resolve the named target port to the backend HTTP port")
		}
		for _, endpoint := range slice.Endpoints {
			if !readyBackendEndpoint(endpoint) {
				continue
			}
			pod, err := s.ownedEndpointPod(ctx, endpoint)
			if apierrors.IsNotFound(err) {
				continue
			}
			if err != nil {
				return nil, err
			}
			address, err := netip.ParseAddr(endpoint.Addresses[0])
			if err != nil || !address.Is4() || address.IsUnspecified() || address.IsLoopback() || address.IsMulticast() || address.IsLinkLocalUnicast() || seen[address.String()] {
				return nil, fmt.Errorf("backend endpoint address is invalid or duplicated")
			}
			seen[address.String()] = true
			if !podReady(pod) {
				continue
			}
			endpoints = append(endpoints, *endpoint.DeepCopy())
		}
	}
	if len(endpoints) < int(s.config.BackendReplicas) {
		return nil, errEndpointPodsPending
	}
	if len(endpoints) > int(s.config.BackendReplicas) || len(endpoints) == 0 {
		return nil, fmt.Errorf("backend EndpointSlice count does not match the approved replicas")
	}
	slices.SortFunc(endpoints, func(a, b discoveryv1.Endpoint) int { return cmp.Compare(a.Addresses[0], b.Addresses[0]) })
	return endpoints, nil
}

func (s *openStackSuite) ownedEndpointPod(ctx context.Context, endpoint discoveryv1.Endpoint) (*corev1.Pod, error) {
	ref := endpoint.TargetRef
	if ref == nil || ref.UID == "" || ref.Kind != "Pod" || ref.Namespace != s.config.Namespace {
		return nil, fmt.Errorf("backend endpoint lacks its Pod identity")
	}
	var pod corev1.Pod
	if err := s.client.Get(ctx, client.ObjectKey{Namespace: ref.Namespace, Name: ref.Name}, &pod); err != nil {
		return nil, err
	}
	owner := metav1.GetControllerOf(&pod)
	if pod.UID != ref.UID || owner == nil || owner.Kind != "ReplicaSet" {
		return nil, fmt.Errorf("backend endpoint no longer identifies a test Pod")
	}
	var replicaSet appsv1.ReplicaSet
	if err := s.client.Get(ctx, client.ObjectKey{Namespace: ref.Namespace, Name: owner.Name}, &replicaSet); err != nil {
		return nil, fmt.Errorf("read backend Pod ReplicaSet: %w", err)
	}
	deployment := metav1.GetControllerOf(&replicaSet)
	if replicaSet.UID != owner.UID || deployment == nil || deployment.Kind != "Deployment" || deployment.UID != s.backendDeploymentUID {
		return nil, fmt.Errorf("backend Pod is outside the test Deployment")
	}
	if len(endpoint.Addresses) != 1 || endpoint.Addresses[0] != pod.Status.PodIP {
		return nil, fmt.Errorf("backend endpoint does not match the test Pod address")
	}
	return &pod, nil
}

func (s *openStackSuite) waitEndpointMemberCount(ctx context.Context, expected int) error {
	return wait.PollUntilContextCancel(ctx, s.config.PollInterval, true, func(ctx context.Context) (bool, error) {
		report, err := s.readOwnershipAudit(ctx, false)
		if err != nil {
			return false, err
		}
		members := 0
		for _, resource := range report.Resources {
			if resource.Service == "Octavia" && resource.Type == "Member" {
				members++
			}
		}
		return members == expected, nil
	})
}
