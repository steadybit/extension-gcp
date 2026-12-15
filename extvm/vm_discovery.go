/*
* Copyright 2023 steadybit GmbH. All rights reserved.
 */

package extvm

import (
	compute "cloud.google.com/go/compute/apiv1"
	"cloud.google.com/go/compute/apiv1/computepb"
	"context"
	"errors"
	"fmt"
	"github.com/googleapis/gax-go/v2"
	"github.com/rs/zerolog/log"
	"github.com/steadybit/discovery-kit/go/discovery_kit_api"
	"github.com/steadybit/discovery-kit/go/discovery_kit_commons"
	"github.com/steadybit/discovery-kit/go/discovery_kit_sdk"
	"github.com/steadybit/extension-gcp/config"
	"github.com/steadybit/extension-gcp/utils"
	"github.com/steadybit/extension-kit/extbuild"
	"github.com/steadybit/extension-kit/extutil"
	"google.golang.org/api/iterator"
	"slices"
	"strings"
	"time"
)

type vmDiscovery struct {
}

var (
	_ discovery_kit_sdk.TargetDescriber          = (*vmDiscovery)(nil)
	_ discovery_kit_sdk.AttributeDescriber       = (*vmDiscovery)(nil)
	_ discovery_kit_sdk.EnrichmentRulesDescriber = (*vmDiscovery)(nil)
)

func NewVirtualMachineDiscovery() discovery_kit_sdk.TargetDiscovery {
	discovery := &vmDiscovery{}
	return discovery_kit_sdk.NewCachedTargetDiscovery(discovery,
		discovery_kit_sdk.WithRefreshTargetsNow(),
		discovery_kit_sdk.WithRefreshTargetsInterval(context.Background(), 30*time.Second),
	)
}

func (d *vmDiscovery) Describe() discovery_kit_api.DiscoveryDescription {
	return discovery_kit_api.DiscoveryDescription{
		Id: TargetIDVM,
		Discover: discovery_kit_api.DescribingEndpointReferenceWithCallInterval{
			CallInterval: new("30s"),
		},
	}
}

func (d *vmDiscovery) DescribeTarget() discovery_kit_api.TargetDescription {
	return discovery_kit_api.TargetDescription{
		Id:      TargetIDVM,
		Version: extbuild.GetSemverVersionStringOrUnknown(),
		Icon:    new(targetIcon),

		// Labels used in the UI
		Label:      discovery_kit_api.PluralLabel{One: "Google Cloud VM instance", Other: "Google Cloud VM instances"},
		ShortLabel: &discovery_kit_api.PluralLabel{One: "VM instance", Other: "VM instances"},

		// Category for the targets to appear in
		Category: new("Cloud (Google)"),

		// Specify attributes shown in table columns and to be used for sorting
		Table: discovery_kit_api.Table{
			Columns: []discovery_kit_api.Column{
				{Attribute: "steadybit.label"},
				{Attribute: attrZone},
				{Attribute: attrRegion},
				{Attribute: attrProjectID},
				{Attribute: attrVmStatus},
				{Attribute: attrClusterName},
			},
			OrderBy: []discovery_kit_api.OrderBy{
				{
					Attribute: "steadybit.label",
					Direction: "ASC",
				},
			},
		},
	}
}

func (d *vmDiscovery) DescribeAttributes() []discovery_kit_api.AttributeDescription {
	return []discovery_kit_api.AttributeDescription{
		{
			Attribute: "gcp-vm.name",
			Label: discovery_kit_api.PluralLabel{
				One:   "VM name",
				Other: "VM names",
			},
		},
		{
			Attribute: attrVmID,
			Label: discovery_kit_api.PluralLabel{
				One:   "VM ID",
				Other: "VM IDs",
			},
		},
		{
			Attribute: attrVmHostname,
			Label: discovery_kit_api.PluralLabel{
				One:   "Hostname",
				Other: "Hostnames",
			},
		},
		{
			Attribute: "gcp-vm.description",
			Label: discovery_kit_api.PluralLabel{
				One:   "Description",
				Other: "Descriptions",
			},
		},
		{
			Attribute: "gcp-vm.cpu-platform",
			Label: discovery_kit_api.PluralLabel{
				One:   "CPU platform",
				Other: "CPU platforms",
			},
		},
		{
			Attribute: "gcp-vm.machine-type",
			Label: discovery_kit_api.PluralLabel{
				One:   "Machine type",
				Other: "Machine types",
			},
		},
		{
			Attribute: "gcp-vm.source-machine-image",
			Label: discovery_kit_api.PluralLabel{
				One:   "Source machine image",
				Other: "Source machine images",
			},
		},
		{
			Attribute: attrVmStatus,
			Label: discovery_kit_api.PluralLabel{
				One:   "Status",
				Other: "Statuses",
			},
		},
		{
			Attribute: "gcp-vm.status-message",
			Label: discovery_kit_api.PluralLabel{
				One:   "Status message",
				Other: "Status messages",
			},
		},
		{
			Attribute: "gcp.zone-url",
			Label: discovery_kit_api.PluralLabel{
				One:   "Zone URL",
				Other: "Zone URLs",
			},
		},
		{
			Attribute: "gcp-vm.tag",
			Label: discovery_kit_api.PluralLabel{
				One:   "Tags",
				Other: "Tags",
			},
		},
		{
			Attribute: "gcp-vm.label",
			Label: discovery_kit_api.PluralLabel{
				One:   "Label",
				Other: "Labels",
			},
		},

		{
			Attribute: attrZone,
			Label: discovery_kit_api.PluralLabel{
				One:   "Zone",
				Other: "Zones",
			},
		},

		{
			Attribute: attrRegion,
			Label: discovery_kit_api.PluralLabel{
				One:   "Region",
				Other: "Regions",
			},
		},

		{
			Attribute: attrProjectID,
			Label: discovery_kit_api.PluralLabel{
				One:   "GCP project ID",
				Other: "GCP project IDs",
			},
		},
		{
			Attribute: attrClusterName,
			Label: discovery_kit_api.PluralLabel{
				One:   "Cluster name",
				Other: "Cluster names",
			},
		},
		{
			Attribute: "gcp-kubernetes-engine.cluster.location",
			Label: discovery_kit_api.PluralLabel{
				One:   "Cluster location",
				Other: "Cluster locations",
			},
		},
	}
}

func (d *vmDiscovery) DiscoverTargets(ctx context.Context) ([]discovery_kit_api.Target, error) {
	return utils.ForEveryConfiguredGcpAccess(func(access *utils.GcpAccess, ctx context.Context) ([]discovery_kit_api.Target, error) {
		client, err := newInstancesClientForAccess(ctx, access)
		if err != nil {
			return nil, fmt.Errorf("failed to get client for project \"%s\": %w", access.ProjectID, err)
		}
		defer func() { _ = client.Close() }()

		instances, err := getAllVirtualMachinesInstances(ctx, client, access.ProjectID)
		if err != nil {
			return nil, fmt.Errorf("failed to list virtual machines in project \"%s\": %w", access.ProjectID, err)
		}
		return instancesToTargets(instances, access.ProjectID), nil
	}, ctx, "virtual-machines")
}

type GCPInstancesApi interface {
	AggregatedList(ctx context.Context, req *computepb.AggregatedListInstancesRequest, opts ...gax.CallOption) *compute.InstancesScopedListPairIterator
}

func getAllVirtualMachinesInstances(ctx context.Context, client GCPInstancesApi, projectID string) ([]*computepb.Instance, error) {
	req := &computepb.AggregatedListInstancesRequest{
		Project: projectID,
	}
	it := client.AggregatedList(ctx, req)
	allInstances := make([]*computepb.Instance, 0)
	for {
		pair, err := it.Next()
		if errors.Is(err, iterator.Done) {
			break
		}
		if err != nil {
			log.Error().Msgf("failed to iterate through instances: %v", err)
			return nil, err
		}
		instances := pair.Value.Instances
		if len(instances) > 0 {
			log.Debug().Msgf("Instances for %s", pair.Key)
			for _, instance := range instances {
				log.Debug().Msgf("- %s %s\n", instance.GetName(), instance.GetMachineType())

				allInstances = append(allInstances, instance)

			}
		}
	}
	return allInstances, nil
}
func instancesToTargets(instances []*computepb.Instance, projectID string) []discovery_kit_api.Target {
	targets := make([]discovery_kit_api.Target, 0)
	for _, instance := range instances {
		targets = instanceToTarget(instance, projectID, targets)
	}
	return discovery_kit_commons.ApplyAttributeExcludes(targets, config.Config.DiscoveryAttributesExcludesVM)
}

func instanceToTarget(instance *computepb.Instance, projectID string, targets []discovery_kit_api.Target) []discovery_kit_api.Target {
	attributes := make(map[string][]string)

	attributes["gcp-vm.name"] = []string{getStringValue(instance.Name)}
	id := fmt.Sprintf("%d", *instance.Id)
	attributes[attrVmID] = []string{id}
	attributes[attrVmHostname] = []string{getHostname(instance)}
	attributes["gcp-vm.description"] = []string{getStringValue(instance.Description)}
	attributes["gcp-vm.cpu-platform"] = []string{getStringValue(instance.CpuPlatform)}
	attributes["gcp-vm.machine-type"] = []string{getStringValue(instance.MachineType)}
	attributes["gcp-vm.source-machine-image"] = []string{getStringValue(instance.SourceMachineImage)}
	attributes[attrVmStatus] = []string{getStringValue(instance.Status)}
	attributes["gcp-vm.status-message"] = []string{getStringValue(instance.StatusMessage)}
	attributes["gcp.zone-url"] = []string{getStringValue(instance.Zone)}
	attributes[attrZone] = []string{getZone(instance)}
	attributes[attrRegion] = []string{getRegion(instance)}
	attributes[attrProjectID] = []string{projectID}
	attributes[attrClusterName] = []string{getMetadata(instance.Metadata, "cluster-name")}
	attributes["gcp-kubernetes-engine.cluster.location"] = []string{getMetadata(instance.Metadata, "cluster-location")}

	for k, v := range instance.Labels {
		attributes[fmt.Sprintf("gcp-vm.label.%s", strings.ToLower(k))] = []string{extutil.ToString(v)}
	}
	if instance.Tags != nil {
		attributes["gcp-vm.tags"] = []string{strings.Join(instance.Tags.Items, ",")}
	}

	targets = append(targets, discovery_kit_api.Target{
		Id:         id,
		TargetType: TargetIDVM,
		Label:      getStringValue(instance.Name),
		Attributes: attributes,
	})
	return targets
}

func getZone(instance *computepb.Instance) string {
	url := getStringValue(instance.Zone)
	lastIndex := strings.LastIndex(url, "/")
	if lastIndex > 0 {
		return url[lastIndex+1:]
	}
	return ""
}

// getRegion derives the region from the instance zone. The Compute API exposes no region field on an
// instance, so we drop the trailing "-<letter>" zone suffix, e.g. "us-central1-a" -> "us-central1".
func getRegion(instance *computepb.Instance) string {
	zone := getZone(instance)
	if i := strings.LastIndex(zone, "-"); i > 0 && len(zone)-i == 2 {
		return zone[:i]
	}
	return ""
}

func getHostname(instance *computepb.Instance) string {
	if instance.Hostname != nil {
		return *instance.Hostname
	}
	return getStringValue(instance.Name)
}

func getMetadata(metadata *computepb.Metadata, key string) string {
	if metadata != nil {
		for _, item := range metadata.Items {
			if getStringValue(item.Key) == key {
				return getStringValue(item.Value)
			}
		}
	}
	return ""
}

func getStringValue(val *string) string {
	if val != nil {
		return *val
	}
	return ""
}

func (d *vmDiscovery) DescribeEnrichmentRules() []discovery_kit_api.TargetEnrichmentRule {
	defaultEnrichmentTargetTypes := []string{
		"com.steadybit.extension_host.host",
		"com.steadybit.extension_kubernetes.kubernetes-node",
		"com.steadybit.extension_host_windows.host",
		"com.steadybit.extension_container.container",
	}
	rules := []discovery_kit_api.TargetEnrichmentRule{
		getToHostEnrichmentRule("host", "com.steadybit.extension_host.host"),
		getToHostEnrichmentRule("k8s-node", "com.steadybit.extension_kubernetes.kubernetes-node"),
		getToHostWindowsEnrichmentRule(),
		getToContainerEnrichmentRule(),
	}
	for _, targetType := range config.Config.EnrichVMDataForTargetTypes {
		if slices.Contains(defaultEnrichmentTargetTypes, targetType) {
			log.Warn().Msgf("Target type %s is already covered by default rules. Omitting.", targetType)
		} else {
			rules = append(rules, getVMToXEnrichmentRule(targetType))
		}
	}
	return rules
}

func getToHostEnrichmentRule(targetName string, targetType string) discovery_kit_api.TargetEnrichmentRule {
	return discovery_kit_api.TargetEnrichmentRule{
		Id:      "com.steadybit.extension_gcp.gcp-vm-to-" + targetName,
		Version: extbuild.GetSemverVersionStringOrUnknown(),
		Src: discovery_kit_api.SourceOrDestination{
			Type: TargetIDVM,
			Selector: map[string]string{
				attrVmHostname: "${dest.host.hostname}",
			},
		},
		Dest: discovery_kit_api.SourceOrDestination{
			Type: targetType,
			Selector: map[string]string{
				"host.hostname": enrichSrcHostname,
			},
		},
		Attributes: []discovery_kit_api.Attribute{
			{
				Matcher: discovery_kit_api.StartsWith,
				Name:    attrPrefixVmLabel,
			},
			{
				Matcher: discovery_kit_api.StartsWith,
				Name:    attrPrefixVm,
			},
			{
				Matcher: discovery_kit_api.StartsWith,
				Name:    attrPrefixGKE,
			},
			{
				Matcher: discovery_kit_api.Equals,
				Name:    attrZone,
			},
			{
				Matcher: discovery_kit_api.Equals,
				Name:    attrRegion,
			},
			{
				Matcher: discovery_kit_api.Equals,
				Name:    attrProjectID,
			},
		},
	}
}

func getToHostWindowsEnrichmentRule() discovery_kit_api.TargetEnrichmentRule {
	return discovery_kit_api.TargetEnrichmentRule{
		Id:      "com.steadybit.extension_gcp.gcp-vm-to-host-windows",
		Version: extbuild.GetSemverVersionStringOrUnknown(),
		Src: discovery_kit_api.SourceOrDestination{
			Type: TargetIDVM,
			Selector: map[string]string{
				attrVmID: "${dest.gcp-vm.id}",
			},
		},
		Dest: discovery_kit_api.SourceOrDestination{
			Type: "com.steadybit.extension_host_windows.host",
			Selector: map[string]string{
				attrVmID: "${src.gcp-vm.id}",
			},
		},
		Attributes: []discovery_kit_api.Attribute{
			{
				Matcher: discovery_kit_api.StartsWith,
				Name:    attrPrefixVmLabel,
			},
			{
				Matcher: discovery_kit_api.StartsWith,
				Name:    attrPrefixVm,
			},
			{
				Matcher: discovery_kit_api.StartsWith,
				Name:    attrPrefixGKE,
			},
			{
				Matcher: discovery_kit_api.Equals,
				Name:    attrZone,
			},
			{
				Matcher: discovery_kit_api.Equals,
				Name:    attrRegion,
			},
			{
				Matcher: discovery_kit_api.Equals,
				Name:    attrProjectID,
			},
		},
	}
}

func getToContainerEnrichmentRule() discovery_kit_api.TargetEnrichmentRule {
	return discovery_kit_api.TargetEnrichmentRule{
		Id:      "com.steadybit.extension_gcp.gcp-vm-to-container",
		Version: extbuild.GetSemverVersionStringOrUnknown(),

		Src: discovery_kit_api.SourceOrDestination{
			Type: TargetIDVM,
			Selector: map[string]string{
				attrVmHostname: "${dest.container.host}",
			},
		},
		Dest: discovery_kit_api.SourceOrDestination{
			Type: "com.steadybit.extension_container.container",
			Selector: map[string]string{
				"container.host": enrichSrcHostname,
			},
		},
		Attributes: []discovery_kit_api.Attribute{
			{
				Matcher: discovery_kit_api.StartsWith,
				Name:    attrPrefixVmLabel,
			},
			{
				Matcher: discovery_kit_api.StartsWith,
				Name:    attrPrefixVm,
			},
			{
				Matcher: discovery_kit_api.StartsWith,
				Name:    attrPrefixGKE,
			},
			{
				Matcher: discovery_kit_api.Equals,
				Name:    attrZone,
			},
			{
				Matcher: discovery_kit_api.Equals,
				Name:    attrRegion,
			},
			{
				Matcher: discovery_kit_api.Equals,
				Name:    attrProjectID,
			},
		},
	}
}

func getVMToXEnrichmentRule(destTargetType string) discovery_kit_api.TargetEnrichmentRule {
	id := fmt.Sprintf("com.steadybit.extension_gcp.vm.instance-to-%s", destTargetType)
	return discovery_kit_api.TargetEnrichmentRule{
		Id:      id,
		Version: extbuild.GetSemverVersionStringOrUnknown(),
		Src: discovery_kit_api.SourceOrDestination{
			Type: TargetIDVM,
			Selector: map[string]string{
				attrVmHostname: "${dest.host.hostname}",
			},
		},
		Dest: discovery_kit_api.SourceOrDestination{
			Type: destTargetType,
			Selector: map[string]string{
				"host.hostname": enrichSrcHostname,
			},
		},
		Attributes: []discovery_kit_api.Attribute{
			{
				Matcher: discovery_kit_api.StartsWith,
				Name:    attrPrefixVmLabel,
			},
			{
				Matcher: discovery_kit_api.Equals,
				Name:    attrVmID,
			},
			{
				Matcher: discovery_kit_api.Equals,
				Name:    attrZone,
			},
			{
				Matcher: discovery_kit_api.Equals,
				Name:    attrRegion,
			},
			{
				Matcher: discovery_kit_api.Equals,
				Name:    attrProjectID,
			},
		},
	}
}
