import { useMemo } from "react";
import Multiselect, { type MultiselectProps } from "@cloudscape-design/components/multiselect";
import Select, { type SelectProps } from "@cloudscape-design/components/select";
import type { SGItem, SubnetItem, VPCItem } from "../../pages/VPCPage";

function formatVpcOption(v: VPCItem): SelectProps.Option {
  return {
    value: v.id,
    label: v.tags?.Name ? `${v.id} (${v.tags.Name})` : v.id,
    description: v.cidr_block,
  };
}

function formatSubnetOption(s: SubnetItem): SelectProps.Option {
  return {
    value: s.id,
    label: s.tags?.Name ? `${s.id} (${s.tags.Name})` : s.id,
    description: `${s.availability_zone} · ${s.cidr_block}`,
    tags: [s.vpc_id, s.map_public_ip_on_launch ? "Public" : "Private"],
  };
}

function formatSgOption(g: SGItem): SelectProps.Option {
  return {
    value: g.id,
    label: `${g.id} (${g.name})`,
    description: g.description || g.vpc_id,
    tags: [g.vpc_id],
  };
}

export interface AwsVpcSelectProps {
  vpcs: VPCItem[];
  value: string;
  onChange: (vpcId: string) => void;
  loading?: boolean;
  allowAll?: boolean;
  allLabel?: string;
  placeholder?: string;
  disabled?: boolean;
  ariaLabel?: string;
}

export function AwsVpcSelect({
  vpcs,
  value,
  onChange,
  loading = false,
  allowAll = false,
  allLabel = "All VPCs",
  placeholder = "Select a VPC",
  disabled = false,
  ariaLabel,
}: AwsVpcSelectProps) {
  const options = useMemo<SelectProps.Option[]>(() => {
    const items = vpcs.map(formatVpcOption);
    return allowAll ? [{ value: "", label: allLabel }, ...items] : items;
  }, [vpcs, allowAll, allLabel]);

  const selectedOption = useMemo<SelectProps.Option | null>(() => {
    if (!value) {
      return allowAll ? { value: "", label: allLabel } : null;
    }
    return options.find((o) => o.value === value) ?? { value, label: value };
  }, [value, allowAll, allLabel, options]);

  return (
    <Select
      selectedOption={selectedOption}
      onChange={({ detail }) => onChange(detail.selectedOption.value || "")}
      options={options}
      filteringType="auto"
      statusType={loading ? "loading" : "finished"}
      loadingText="Loading VPCs..."
      empty="No VPCs found in this region"
      placeholder={placeholder}
      disabled={disabled}
      ariaLabel={ariaLabel}
    />
  );
}

export interface AwsSubnetSelectProps {
  subnets: SubnetItem[];
  value: string;
  onChange: (subnetId: string) => void;
  vpcId?: string;
  loading?: boolean;
  placeholder?: string;
  disabled?: boolean;
  ariaLabel?: string;
}

export function AwsSubnetSelect({
  subnets,
  value,
  onChange,
  vpcId,
  loading = false,
  placeholder = "Select a subnet",
  disabled = false,
  ariaLabel,
}: AwsSubnetSelectProps) {
  const options = useMemo<SelectProps.Option[]>(() => {
    const list = vpcId ? subnets.filter((s) => s.vpc_id === vpcId) : subnets;
    return list.map(formatSubnetOption);
  }, [subnets, vpcId]);

  const selectedOption = useMemo<SelectProps.Option | null>(() => {
    if (!value) return null;
    return options.find((o) => o.value === value) ?? { value, label: value };
  }, [value, options]);

  return (
    <Select
      selectedOption={selectedOption}
      onChange={({ detail }) => onChange(detail.selectedOption.value || "")}
      options={options}
      filteringType="auto"
      statusType={loading ? "loading" : "finished"}
      loadingText="Loading subnets..."
      empty="No subnets found"
      placeholder={placeholder}
      disabled={disabled}
      ariaLabel={ariaLabel}
    />
  );
}

export interface AwsSubnetMultiselectProps {
  subnets: SubnetItem[];
  values: string[];
  onChange: (subnetIds: string[]) => void;
  vpcId?: string;
  loading?: boolean;
  placeholder?: string;
  disabled?: boolean;
  ariaLabel?: string;
}

export function AwsSubnetMultiselect({
  subnets,
  values,
  onChange,
  vpcId,
  loading = false,
  placeholder = "Select subnets",
  disabled = false,
  ariaLabel,
}: AwsSubnetMultiselectProps) {
  const options = useMemo<MultiselectProps.Option[]>(() => {
    const list = vpcId ? subnets.filter((s) => s.vpc_id === vpcId) : subnets;
    return list.map(formatSubnetOption);
  }, [subnets, vpcId]);

  const selectedOptions = useMemo<MultiselectProps.Option[]>(() => {
    const allFormatted = new Map(subnets.map((s) => [s.id, formatSubnetOption(s)]));
    return values.map((id) => options.find((o) => o.value === id) ?? allFormatted.get(id) ?? { value: id, label: id });
  }, [values, options, subnets]);

  return (
    <Multiselect
      selectedOptions={selectedOptions}
      onChange={({ detail }) => onChange(detail.selectedOptions.map((o) => o.value || "").filter(Boolean))}
      options={options}
      filteringType="auto"
      statusType={loading ? "loading" : "finished"}
      loadingText="Loading subnets..."
      empty="No subnets found"
      placeholder={placeholder}
      disabled={disabled}
      ariaLabel={ariaLabel}
    />
  );
}

export interface AwsSecurityGroupSelectProps {
  securityGroups: SGItem[];
  value: string;
  onChange: (sgId: string) => void;
  vpcId?: string;
  loading?: boolean;
  placeholder?: string;
  disabled?: boolean;
  ariaLabel?: string;
}

export function AwsSecurityGroupSelect({
  securityGroups,
  value,
  onChange,
  vpcId,
  loading = false,
  placeholder = "Select a security group",
  disabled = false,
  ariaLabel,
}: AwsSecurityGroupSelectProps) {
  const options = useMemo<SelectProps.Option[]>(() => {
    const list = vpcId ? securityGroups.filter((g) => g.vpc_id === vpcId) : securityGroups;
    return list.map(formatSgOption);
  }, [securityGroups, vpcId]);

  const selectedOption = useMemo<SelectProps.Option | null>(() => {
    if (!value) return null;
    return options.find((o) => o.value === value) ?? { value, label: value };
  }, [value, options]);

  return (
    <Select
      selectedOption={selectedOption}
      onChange={({ detail }) => onChange(detail.selectedOption.value || "")}
      options={options}
      filteringType="auto"
      statusType={loading ? "loading" : "finished"}
      loadingText="Loading security groups..."
      empty="No security groups found"
      placeholder={placeholder}
      disabled={disabled}
      ariaLabel={ariaLabel}
    />
  );
}

export interface AwsSecurityGroupMultiselectProps {
  securityGroups: SGItem[];
  values: string[];
  onChange: (sgIds: string[]) => void;
  vpcId?: string;
  loading?: boolean;
  placeholder?: string;
  disabled?: boolean;
  ariaLabel?: string;
}

export function AwsSecurityGroupMultiselect({
  securityGroups,
  values,
  onChange,
  vpcId,
  loading = false,
  placeholder = "Select security groups",
  disabled = false,
  ariaLabel,
}: AwsSecurityGroupMultiselectProps) {
  const options = useMemo<MultiselectProps.Option[]>(() => {
    const list = vpcId ? securityGroups.filter((g) => g.vpc_id === vpcId) : securityGroups;
    return list.map(formatSgOption);
  }, [securityGroups, vpcId]);

  const selectedOptions = useMemo<MultiselectProps.Option[]>(() => {
    const allFormatted = new Map(securityGroups.map((g) => [g.id, formatSgOption(g)]));
    return values.map((id) => options.find((o) => o.value === id) ?? allFormatted.get(id) ?? { value: id, label: id });
  }, [values, options, securityGroups]);

  return (
    <Multiselect
      selectedOptions={selectedOptions}
      onChange={({ detail }) => onChange(detail.selectedOptions.map((o) => o.value || "").filter(Boolean))}
      options={options}
      filteringType="auto"
      statusType={loading ? "loading" : "finished"}
      loadingText="Loading security groups..."
      empty="No security groups found"
      placeholder={placeholder}
      disabled={disabled}
      ariaLabel={ariaLabel}
    />
  );
}
