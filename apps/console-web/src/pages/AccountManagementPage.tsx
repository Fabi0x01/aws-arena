import { useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ColumnLayout from "@cloudscape-design/components/column-layout";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import KeyValuePairs from "@cloudscape-design/components/key-value-pairs";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import { awsRest } from "../awsClient";
import { AccessDeniedAlert } from "../components/AccessDeniedAlert";
import {
  AwsCopyableValue,
  AwsInfoLink,
  useAwsCollection,
  type AwsColumnDef,
} from "../components/aws";
import { useConsole, useFlash, useLayoutContentType } from "../context/ConsoleContext";

interface ContactInfo {
  FullName?: string;
  AddressLine1?: string;
  City?: string;
  StateOrRegion?: string;
  PostalCode?: string;
  CountryCode?: string;
  PhoneNumber?: string;
  CompanyName?: string;
}

interface RegionRow {
  RegionName: string;
  RegionOptStatus: string;
}

const ALT_TYPES = ["BILLING", "OPERATIONS", "SECURITY"].map((v) => ({ label: v, value: v }));

export function AccountManagementPage() {
  const { route } = useConsole();
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const view = route.view === "regions" ? "regions" : "contact";
  useLayoutContentType(view === "regions" ? "table" : "default");

  const [busy, setBusy] = useState(false);

  const infoQ = useQuery({
    queryKey: ["account", "info"],
    queryFn: () =>
      awsRest<{ AccountId?: string; AccountName?: string; AccountCreatedDate?: string }>(
        "account",
        "GetAccountInformation",
        "POST",
        "/getAccountInformation",
        { body: {}, region: "us-east-1", parseJson: true },
      ),
    enabled: view === "contact",
  });

  const contactQ = useQuery({
    queryKey: ["account", "contact"],
    queryFn: () =>
      awsRest<{ ContactInformation?: ContactInfo }>(
        "account",
        "GetContactInformation",
        "POST",
        "/getContactInformation",
        { body: {}, region: "us-east-1", parseJson: true },
      ),
    enabled: view === "contact",
  });

  const [altType, setAltType] = useState("SECURITY");
  const [altName, setAltName] = useState("");
  const [altEmail, setAltEmail] = useState("");
  const [altPhone, setAltPhone] = useState("");
  const [altTitle, setAltTitle] = useState("");

  const [acctName, setAcctName] = useState("");
  const [fullName, setFullName] = useState("");
  const [company, setCompany] = useState("");
  const [phone, setPhone] = useState("");
  const [city, setCity] = useState("");

  useEffect(() => {
    if (infoQ.data?.AccountName) setAcctName(infoQ.data.AccountName);
  }, [infoQ.data?.AccountName]);

  useEffect(() => {
    const ci = contactQ.data?.ContactInformation;
    if (!ci) return;
    setFullName(ci.FullName || "");
    setCompany(ci.CompanyName || "");
    setPhone(ci.PhoneNumber || "");
    setCity(ci.City || "");
  }, [contactQ.data]);

  const regionsQ = useQuery({
    queryKey: ["account", "regions"],
    queryFn: () =>
      awsRest<{ Regions?: RegionRow[] }>(
        "account",
        "ListRegions",
        "POST",
        "/listRegions",
        { body: {}, region: "us-east-1", parseJson: true },
      ),
    enabled: view === "regions",
  });

  const run = async (label: string, fn: () => Promise<unknown>) => {
    setBusy(true);
    try {
      await fn();
      notifySuccess(label);
      await qc.invalidateQueries({ queryKey: ["account"] });
    } catch (e) {
      notifyError(`${label} failed`, e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const regionCols = useMemo<AwsColumnDef<RegionRow>[]>(
    () => [
      { id: "name", header: "Region", alwaysVisible: true, sortValue: (r) => r.RegionName, cell: (r) => <span className="aws-mono">{r.RegionName}</span> },
      {
        id: "status",
        header: "Opt-in status",
        sortValue: (r) => r.RegionOptStatus,
        cell: (r) => (
          <StatusIndicator type={r.RegionOptStatus.startsWith("ENABLED") ? "success" : "stopped"}>
            {r.RegionOptStatus}
          </StatusIndicator>
        ),
      },
      {
        id: "actions",
        header: "Actions",
        cell: (r) =>
          r.RegionOptStatus === "ENABLED_BY_DEFAULT" ? (
            <Box color="text-body-secondary">Default</Box>
          ) : (
            <Button
              disabled={busy}
              onClick={() => {
                const enable = r.RegionOptStatus !== "ENABLED";
                void run(`${enable ? "Enabled" : "Disabled"} ${r.RegionName}`, () =>
                  awsRest(
                    "account",
                    enable ? "EnableRegion" : "DisableRegion",
                    "POST",
                    enable ? "/enableRegion" : "/disableRegion",
                    { body: { RegionName: r.RegionName }, region: "us-east-1", parseJson: true },
                  ),
                );
              }}
            >
              {r.RegionOptStatus === "ENABLED" ? "Disable" : "Enable"}
            </Button>
          ),
      },
    ],
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [busy],
  );

  const regionsCol = useAwsCollection<RegionRow>({
    items: regionsQ.data?.Regions ?? [],
    columnDefinitions: regionCols,
    trackBy: (r) => r.RegionName,
    storageKey: "account.regions",
    filterMode: "property",
    filteringPlaceholder: "Filter AWS Regions",
    filteringProperties: [
      { key: "name", propertyLabel: "Region", getValue: (r) => r.RegionName },
      { key: "status", propertyLabel: "Status", getValue: (r) => r.RegionOptStatus },
    ],
    stickyHeader: false,
    loading: regionsQ.isLoading,
    emptyTitle: "No regions",
    emptySubtitle: "No AWS Region opt-in entries returned.",
    tableLabel: "AWS Regions",
  });

  if (view === "regions") {
    return (
      <SpaceBetween size="l">
        {regionsQ.error && <AccessDeniedAlert error={regionsQ.error} />}
        <Table<RegionRow>
          {...regionsCol.tableProps}
          stickyHeader={false}
          header={
            <Header
              variant="h1"
              counter={regionsCol.headerCounter}
              info={<AwsInfoLink service="account" view="regions" />}
              description="Enable or disable opt-in AWS Regions for this account."
              actions={<Button iconName="refresh" onClick={() => void regionsQ.refetch()} />}
            >
              AWS Regions
            </Header>
          }
        />
      </SpaceBetween>
    );
  }

  return (
    <SpaceBetween size="l">
      <Header
        variant="h1"
        info={<AwsInfoLink service="account" view="contact" />}
        description="Manage account metadata, primary contact details, and alternate contacts."
        actions={<Button iconName="refresh" onClick={() => void qc.invalidateQueries({ queryKey: ["account"] })} />}
      >
        Account settings
      </Header>
      {(infoQ.error || contactQ.error) && <AccessDeniedAlert error={infoQ.error || contactQ.error} />}

      <Container header={<Header variant="h2">Account information</Header>}>
        <SpaceBetween size="m">
          <KeyValuePairs
            columns={3}
            items={[
              { label: "Account ID", value: <AwsCopyableValue value={infoQ.data?.AccountId || "—"} copyLabel="Account ID" /> },
              { label: "Account name", value: infoQ.data?.AccountName || "—" },
              { label: "Created", value: infoQ.data?.AccountCreatedDate || "—" },
            ]}
          />
          <ColumnLayout columns={2}>
            <FormField label="Update account name">
              <Input value={acctName} onChange={({ detail }) => setAcctName(detail.value)} />
            </FormField>
            <Box padding={{ top: "l" }}>
              <Button
                variant="primary"
                loading={busy}
                disabled={!acctName.trim()}
                onClick={() =>
                  void run("Updated account name", () =>
                    awsRest("account", "PutAccountName", "POST", "/putAccountName", {
                      body: { AccountName: acctName.trim() },
                      region: "us-east-1",
                      parseJson: true,
                    }),
                  )
                }
              >
                Save account name
              </Button>
            </Box>
          </ColumnLayout>
        </SpaceBetween>
      </Container>

      <Container header={<Header variant="h2">Primary contact information</Header>}>
        <SpaceBetween size="m">
          <ColumnLayout columns={2}>
            <FormField label="Full name"><Input value={fullName} onChange={({ detail }) => setFullName(detail.value)} /></FormField>
            <FormField label="Company name"><Input value={company} onChange={({ detail }) => setCompany(detail.value)} /></FormField>
            <FormField label="Phone number"><Input value={phone} onChange={({ detail }) => setPhone(detail.value)} /></FormField>
            <FormField label="City"><Input value={city} onChange={({ detail }) => setCity(detail.value)} /></FormField>
          </ColumnLayout>
          <Button
            variant="primary"
            loading={busy}
            onClick={() =>
              void run("Updated primary contact", () =>
                awsRest("account", "PutContactInformation", "POST", "/putContactInformation", {
                  body: {
                    ContactInformation: {
                      ...contactQ.data?.ContactInformation,
                      FullName: fullName,
                      CompanyName: company,
                      PhoneNumber: phone,
                      City: city,
                    },
                  },
                  region: "us-east-1",
                  parseJson: true,
                }),
              )
            }
          >
            Save contact
          </Button>
        </SpaceBetween>
      </Container>

      <Container header={<Header variant="h2">Alternate contacts</Header>}>
        <SpaceBetween size="m">
          <ColumnLayout columns={2}>
            <FormField label="Contact type">
              <Select
                selectedOption={ALT_TYPES.find((o) => o.value === altType) ?? ALT_TYPES[2]}
                onChange={({ detail }) => setAltType(detail.selectedOption.value || "SECURITY")}
                options={ALT_TYPES}
              />
            </FormField>
            <FormField label="Name"><Input value={altName} onChange={({ detail }) => setAltName(detail.value)} /></FormField>
            <FormField label="Email address"><Input value={altEmail} onChange={({ detail }) => setAltEmail(detail.value)} /></FormField>
            <FormField label="Phone number"><Input value={altPhone} onChange={({ detail }) => setAltPhone(detail.value)} /></FormField>
            <FormField label="Title"><Input value={altTitle} onChange={({ detail }) => setAltTitle(detail.value)} /></FormField>
          </ColumnLayout>
          <SpaceBetween direction="horizontal" size="xs">
            <Button
              variant="primary"
              loading={busy}
              disabled={!altName.trim() || !altEmail.trim()}
              onClick={() =>
                void run(`Saved ${altType} alternate contact`, () =>
                  awsRest("account", "PutAlternateContact", "POST", "/putAlternateContact", {
                    body: { AlternateContactType: altType, Name: altName, EmailAddress: altEmail, PhoneNumber: altPhone, Title: altTitle },
                    region: "us-east-1",
                    parseJson: true,
                  }),
                )
              }
            >
              Save alternate contact
            </Button>
            <Button
              disabled={busy}
              onClick={() =>
                void run(`Deleted ${altType} alternate contact`, () =>
                  awsRest("account", "DeleteAlternateContact", "POST", "/deleteAlternateContact", {
                    body: { AlternateContactType: altType },
                    region: "us-east-1",
                    parseJson: true,
                  }),
                )
              }
            >
              Remove {altType}
            </Button>
          </SpaceBetween>
        </SpaceBetween>
      </Container>
    </SpaceBetween>
  );
}
