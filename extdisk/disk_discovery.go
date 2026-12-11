/*
 * Copyright 2026 steadybit GmbH. All rights reserved.
 */

package extdisk

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	compute "cloud.google.com/go/compute/apiv1"
	"cloud.google.com/go/compute/apiv1/computepb"
	"github.com/rs/zerolog/log"
	"github.com/steadybit/discovery-kit/go/discovery_kit_api"
	"github.com/steadybit/discovery-kit/go/discovery_kit_commons"
	"github.com/steadybit/discovery-kit/go/discovery_kit_sdk"
	"github.com/steadybit/extension-gcp/config"
	"github.com/steadybit/extension-gcp/utils"
	"github.com/steadybit/extension-kit/extbuild"
	"github.com/steadybit/extension-kit/extutil"
	"google.golang.org/api/iterator"
)

const (
	TargetIDDisk = "com.steadybit.extension_gcp.persistent-disk"
	targetIcon   = "data:image/svg+xml;base64,PHN2ZyB2aWV3Qm94PSIwIDAgNTEyIDUxMiIgZmlsbD0ibm9uZSIgeG1sbnM9Imh0dHA6Ly93d3cudzMub3JnLzIwMDAvc3ZnIj4KICA8cGF0aCBkPSJNNDI3LjQ5MSwyNTUuODRsLS4wOTQuMDc4LjA1NC4wODItMTEzLjIzMSwxNzBoLTg5LjY0OWwtMTguNTcyLDEwLjg1Mi0yLjc2MiwyMS4xNDhoMTA3LjAzNGMxMy4xMDYsMCwyNS4zNTUtNi42MzcsMzIuNzY3LTE3Ljc1NWwxMDMuNjg5LTE1NS41NTEtMS45MjktMjQuNzMtMTcuMzA3LTQuMTI0aDBaIiBmaWxsPSJjdXJyZW50Q29sb3IiIC8+CiAgPHBhdGggZD0iTTE5OS4zNTQsMjM0LjEyMmwtNTAuMTQtNzUuMjA5LTE5LjIxNiw2LjMzNnYyMi41MDVsNDUuNTA2LDY4LjI0Ni00NS41MDYsNjguMjQ2djIwLjUzMmwxOS4yMTYsOC4zMSw1MC4xMzktNzUuMjA5YzguODYxLTEzLjI5MSw4Ljg2MS0zMC40NjcsMC00My43NTdoLjAwMVoiIGZpbGw9ImN1cnJlbnRDb2xvciIgLz4KICA8cGF0aCBkPSJNMTkxLjkzOSw0MTcuMjE0aDBsLTEwNy40MS0xNjEuMjE0LDEwNy40MjItMTYxLjIzMi4wMjMtMjAuOTMzLTE4LjkyNi03LjQyYy0xLjQ4NCwxLjU4MS0yLjg2LDMuMjg0LTQuMDg3LDUuMTI0TDYwLjYzNiwyMzQuMDQ0Yy04Ljg0OCwxMy4yNzMtOC44NDgsMzAuNDI1LDAsNDMuNjk0bDEwOC4zMjYsMTYyLjUwOGMxLjI0OCwxLjg3MSwyLjY0MywzLjYwMyw0LjE0NSw1LjIxLDAsLjAwMS4wMDIuMDAyLjAwMy4wMDNsMTguODY1LTYuOTU3LS4wMzUtMjEuMjg3aC0uMDAxWiIgZmlsbD0iY3VycmVudENvbG9yIiAvPgogIDxwYXRoIGQ9Ik0yOTkuNDQ1LDI1NmwtMTA3LjUwNSwxNjEuMjE0aDBsLTE4LjgzLDI4LjI0NWM3LjQyNSw3LjkzOSwxNy43MiwxMi41NDEsMjguNjE5LDEyLjU0MWgxLjUwOWwyMS4zMzQtMzIsOTQuMTM5LTE0MS4xMDMtMy4xNzMtMjMuOTQ0LTE2LjA5My00Ljk1M1oiIGZpbGw9ImN1cnJlbnRDb2xvciIgLz4KICA8cGF0aCBkPSJNNDUxLjM2NCwyMzQuMDQ1bC0xMDguMzI2LTE2Mi41MDhjLTcuMzIyLTEwLjk4MS0xOS41Ny0xNy41MzctMzIuNzY3LTE3LjUzN2gtMTA4LjU0M2MtMTAuOTczLDAtMjEuMjc5LDQuNTQ0LTI4LjY1NCwxMi4zODVsMTguODk5LDI4LjM0OS0uMDIzLjAzNGgwbC4wMTItLjAxOSwxMDcuNDgxLDE2MS4yNTEsMTkuMjY2LDI4Ljg5Nyw0LjY0NS02Ljk2MmM4Ljg1OS0xMy4yOSw4Ljg1OS0zMC40NjYsMC00My43NTVsLTk4Ljc2Ny0xNDguMTgxaDg5LjYzMmwxMTMuMTc3LDE2OS45MTguMDk0LS4wNzgsMTkuMjM2LDI4Ljg1NCw0LjYzNi02Ljk1NGM4Ljg0OS0xMy4yNzEsOC44NDktMzAuNDIyLjAwMS00My42OTRoMFoiIGZpbGw9ImN1cnJlbnRDb2xvciIgLz4KPC9zdmc+"

	// Attribute names extracted per Sonar go:S1192.
	attrType      = "gcp.persistent-disk.type"
	attrSizeGB    = "gcp.persistent-disk.size-gb"
	attrZone      = "gcp.persistent-disk.zone"
	attrProjectID = "gcp.project.id"
)

type diskDiscovery struct{}

var (
	_ discovery_kit_sdk.TargetDescriber    = (*diskDiscovery)(nil)
	_ discovery_kit_sdk.AttributeDescriber = (*diskDiscovery)(nil)
)

func NewDiskDiscovery() discovery_kit_sdk.TargetDiscovery {
	return discovery_kit_sdk.NewCachedTargetDiscovery(&diskDiscovery{},
		discovery_kit_sdk.WithRefreshTargetsNow(),
		discovery_kit_sdk.WithRefreshTargetsInterval(context.Background(), 60*time.Second),
	)
}

func (d *diskDiscovery) Describe() discovery_kit_api.DiscoveryDescription {
	return discovery_kit_api.DiscoveryDescription{
		Id:       TargetIDDisk,
		Discover: discovery_kit_api.DescribingEndpointReferenceWithCallInterval{CallInterval: extutil.Ptr("60s")},
	}
}

func (d *diskDiscovery) DescribeTarget() discovery_kit_api.TargetDescription {
	return discovery_kit_api.TargetDescription{
		Id:         TargetIDDisk,
		Version:    extbuild.GetSemverVersionStringOrUnknown(),
		Icon:       extutil.Ptr(targetIcon),
		Label:      discovery_kit_api.PluralLabel{One: "Google Cloud persistent disk", Other: "Google Cloud persistent disks"},
		ShortLabel: &discovery_kit_api.PluralLabel{One: "Persistent disk", Other: "Persistent disks"},
		Category:   extutil.Ptr("Cloud (Google)"),
		Table: discovery_kit_api.Table{
			Columns: []discovery_kit_api.Column{
				{Attribute: "steadybit.label"},
				{Attribute: attrType},
				{Attribute: attrSizeGB},
				{Attribute: attrZone},
				{Attribute: attrProjectID},
			},
			OrderBy: []discovery_kit_api.OrderBy{{Attribute: "steadybit.label", Direction: "ASC"}},
		},
	}
}

func (d *diskDiscovery) DescribeAttributes() []discovery_kit_api.AttributeDescription {
	return []discovery_kit_api.AttributeDescription{
		{Attribute: "gcp.persistent-disk.name", Label: discovery_kit_api.PluralLabel{One: "Disk name", Other: "Disk names"}},
		{Attribute: attrType, Label: discovery_kit_api.PluralLabel{One: "Disk type", Other: "Disk types"}},
		{Attribute: attrSizeGB, Label: discovery_kit_api.PluralLabel{One: "Disk size (GiB)", Other: "Disk sizes (GiB)"}},
		{Attribute: attrZone, Label: discovery_kit_api.PluralLabel{One: "Disk zone", Other: "Disk zones"}},
		{Attribute: "gcp.persistent-disk.region", Label: discovery_kit_api.PluralLabel{One: "Disk region", Other: "Disk regions"}},
		{Attribute: "gcp.persistent-disk.status", Label: discovery_kit_api.PluralLabel{One: "Disk status", Other: "Disk statuses"}},
		{Attribute: "gcp.persistent-disk.users", Label: discovery_kit_api.PluralLabel{One: "Disk attached VM", Other: "Disk attached VMs"}},
		{Attribute: "gcp.persistent-disk.source-image", Label: discovery_kit_api.PluralLabel{One: "Disk source image", Other: "Disk source images"}},
		{Attribute: "gcp.persistent-disk.source-snapshot", Label: discovery_kit_api.PluralLabel{One: "Disk source snapshot", Other: "Disk source snapshots"}},
		{Attribute: "gcp.persistent-disk.kms-key-name", Label: discovery_kit_api.PluralLabel{One: "Disk KMS key name", Other: "Disk KMS key names"}},
		{Attribute: "gcp.persistent-disk.physical-block-size-bytes", Label: discovery_kit_api.PluralLabel{One: "Disk physical block size", Other: "Disk physical block sizes"}},
		{Attribute: "gcp.persistent-disk.provisioned-iops", Label: discovery_kit_api.PluralLabel{One: "Disk provisioned IOPS", Other: "Disk provisioned IOPS"}},
		{Attribute: "gcp.persistent-disk.provisioned-throughput", Label: discovery_kit_api.PluralLabel{One: "Disk provisioned throughput", Other: "Disk provisioned throughputs"}},
		{Attribute: "gcp.persistent-disk.architecture", Label: discovery_kit_api.PluralLabel{One: "Disk architecture", Other: "Disk architectures"}},
	}
}

func (d *diskDiscovery) DiscoverTargets(ctx context.Context) ([]discovery_kit_api.Target, error) {
	return utils.ForEveryConfiguredGcpAccess(func(access *utils.GcpAccess, ctx context.Context) ([]discovery_kit_api.Target, error) {
		client, err := compute.NewDisksRESTClient(ctx, access.ClientOptions...)
		if err != nil {
			return nil, fmt.Errorf("failed to create Disks client for project \"%s\": %w", access.ProjectID, err)
		}
		defer func() { _ = client.Close() }()
		return getAllDisks(ctx, client, access.ProjectID)
	}, ctx, "persistent-disk")
}

func getAllDisks(ctx context.Context, client *compute.DisksClient, projectID string) ([]discovery_kit_api.Target, error) {
	targets := make([]discovery_kit_api.Target, 0)
	it := client.AggregatedList(ctx, &computepb.AggregatedListDisksRequest{Project: projectID})
	for {
		pair, err := it.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			log.Warn().Err(err).Str("project", projectID).Msg("Failed to aggregate-list disks")
			return nil, err
		}
		if pair.Value == nil {
			continue
		}
		zone, region := classifyScope(pair.Key)
		for _, disk := range pair.Value.Disks {
			targets = append(targets, toDiskTarget(disk, zone, region, projectID))
		}
	}
	return discovery_kit_commons.ApplyAttributeExcludes(targets, config.Config.DiscoveryAttributesExcludesPersistentDisk), nil
}

func classifyScope(key string) (zone, region string) {
	switch {
	case strings.HasPrefix(key, "zones/"):
		return strings.TrimPrefix(key, "zones/"), ""
	case strings.HasPrefix(key, "regions/"):
		return "", strings.TrimPrefix(key, "regions/")
	}
	return "", ""
}

func toDiskTarget(disk *computepb.Disk, zone, region, projectID string) discovery_kit_api.Target {
	attributes := make(map[string][]string)
	attributes[attrProjectID] = []string{projectID}
	attributes["gcp.persistent-disk.name"] = []string{disk.GetName()}
	if zone != "" {
		attributes[attrZone] = []string{zone}
	}
	if region != "" {
		attributes["gcp.persistent-disk.region"] = []string{region}
	}
	if t := disk.GetType(); t != "" {
		// type is a URL; surface the last path component for readability.
		if i := strings.LastIndex(t, "/"); i >= 0 {
			attributes[attrType] = []string{t[i+1:]}
		} else {
			attributes[attrType] = []string{t}
		}
	}
	if v := disk.GetSizeGb(); v > 0 {
		attributes[attrSizeGB] = []string{strconv.Itoa(int(v))}
	}
	if v := disk.GetStatus(); v != "" {
		attributes["gcp.persistent-disk.status"] = []string{v}
	}
	if users := disk.GetUsers(); len(users) > 0 {
		sorted := append([]string(nil), users...)
		sort.Strings(sorted)
		attributes["gcp.persistent-disk.users"] = sorted
	}
	if v := disk.GetSourceImage(); v != "" {
		attributes["gcp.persistent-disk.source-image"] = []string{v}
	}
	if v := disk.GetSourceSnapshot(); v != "" {
		attributes["gcp.persistent-disk.source-snapshot"] = []string{v}
	}
	if dek := disk.GetDiskEncryptionKey(); dek != nil && dek.GetKmsKeyName() != "" {
		attributes["gcp.persistent-disk.kms-key-name"] = []string{dek.GetKmsKeyName()}
	}
	if v := disk.GetPhysicalBlockSizeBytes(); v > 0 {
		attributes["gcp.persistent-disk.physical-block-size-bytes"] = []string{strconv.Itoa(int(v))}
	}
	if v := disk.GetProvisionedIops(); v > 0 {
		attributes["gcp.persistent-disk.provisioned-iops"] = []string{strconv.Itoa(int(v))}
	}
	if v := disk.GetProvisionedThroughput(); v > 0 {
		attributes["gcp.persistent-disk.provisioned-throughput"] = []string{strconv.Itoa(int(v))}
	}
	if v := disk.GetArchitecture(); v != "" {
		attributes["gcp.persistent-disk.architecture"] = []string{v}
	}
	for k, v := range disk.GetLabels() {
		attributes[fmt.Sprintf("gcp.persistent-disk.label.%s", strings.ToLower(k))] = []string{v}
	}

	return discovery_kit_api.Target{
		Id:         disk.GetSelfLink(),
		TargetType: TargetIDDisk,
		Label:      disk.GetName(),
		Attributes: attributes,
	}
}
