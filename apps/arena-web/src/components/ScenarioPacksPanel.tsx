import { useState } from "react";
import Alert from "@cloudscape-design/components/alert";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Checkbox from "@cloudscape-design/components/checkbox";
import ColumnLayout from "@cloudscape-design/components/column-layout";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import Textarea from "@cloudscape-design/components/textarea";
import { exportScenarioPack, importScenarioPack, type PackImportResult } from "../api";

interface ScenarioPacksPanelProps {
  onImported: () => Promise<void>;
}

const TRACKS = ["All", "SAA-C03", "SOA-C03", "DVA-C03", "SAP-C03", "SCS-C03", "ANS-C01"];

export function ScenarioPacksPanel({ onImported }: ScenarioPacksPanelProps) {
  const [scope, setScope] = useState<"custom" | "curated" | "all">("custom");
  const [format, setFormat] = useState<"json" | "yaml">("yaml");
  const [track, setTrack] = useState("All");
  const [exportPreview, setExportPreview] = useState("");
  const [exporting, setExporting] = useState(false);

  const [importText, setImportText] = useState("");
  const [importFormat, setImportFormat] = useState<"" | "json" | "yaml">("");
  const [overwrite, setOverwrite] = useState(false);
  const [importing, setImporting] = useState(false);
  const [importResult, setImportResult] = useState<PackImportResult | null>(null);
  const [errMsg, setErrMsg] = useState<string | null>(null);

  const handleExport = async () => {
    setExporting(true);
    setErrMsg(null);
    try {
      const res = await exportScenarioPack({ scope, format, track });
      setExportPreview(res.text);
      const blob = new Blob([res.text], { type: res.contentType });
      const url = URL.createObjectURL(blob);
      const a = document.createElement("a");
      a.href = url;
      a.download = res.filename;
      a.click();
      window.setTimeout(() => URL.revokeObjectURL(url), 1000);
    } catch (e) {
      setErrMsg(`Export failed: ${String(e)}`);
    } finally {
      setExporting(false);
    }
  };

  const handleFileChange = (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    if (!file) return;
    if (file.size > 4 * 1024 * 1024) {
      setErrMsg("Pack file exceeds the 4 MiB upload limit.");
      e.target.value = "";
      return;
    }
    const lower = file.name.toLowerCase();
    if (lower.endsWith(".json")) setImportFormat("json");
    else if (lower.endsWith(".yaml") || lower.endsWith(".yml")) setImportFormat("yaml");
    else setImportFormat("");
    const reader = new FileReader();
    reader.onload = () => setImportText(String(reader.result ?? ""));
    reader.onerror = () => setErrMsg(`Failed to read file "${file.name}".`);
    reader.readAsText(file);
    e.target.value = "";
  };

  const runImport = async (dryRun: boolean) => {
    if (!importText.trim()) {
      setErrMsg("Paste pack JSON/YAML or select a file to import.");
      return;
    }
    setImporting(true);
    setErrMsg(null);
    setImportResult(null);
    try {
      const res = await importScenarioPack({
        format: importFormat,
        content: importText,
        overwrite,
        dry_run: dryRun,
      });
      setImportResult(res);
      if (!dryRun && (res.imported?.length ?? 0) > 0) {
        await onImported();
      }
    } catch (e) {
      setErrMsg(`Import failed: ${String(e)}`);
    } finally {
      setImporting(false);
    }
  };

  return (
    <SpaceBetween size="m">
      {errMsg && <Alert type="error" dismissible onDismiss={() => setErrMsg(null)}>{errMsg}</Alert>}

      <Container
        header={
          <Header
            variant="h2"
            description="Export portable AWS Arena packs (schema aws-arena/pack/v1) for backup or sharing"
            actions={
              <Button variant="primary" loading={exporting} onClick={handleExport}>
                Download Pack
              </Button>
            }
          >
            Export Scenario Pack
          </Header>
        }
      >
        <SpaceBetween size="s">
          <ColumnLayout columns={3}>
            <FormField label="Scope">
              <Select
                selectedOption={{ label: scope, value: scope }}
                onChange={({ detail }) => setScope((detail.selectedOption.value as "custom" | "curated" | "all") || "custom")}
                options={[
                  { label: "Custom & AI Studio scenarios", value: "custom" },
                  { label: "Curated scenarios", value: "curated" },
                  { label: "All scenarios", value: "all" },
                ]}
              />
            </FormField>
            <FormField label="Track Filter">
              <Select
                selectedOption={{ label: track, value: track }}
                onChange={({ detail }) => setTrack(detail.selectedOption.value || "All")}
                options={TRACKS.map((t) => ({ label: t, value: t }))}
              />
            </FormField>
            <FormField label="Format">
              <Select
                selectedOption={{ label: format.toUpperCase(), value: format }}
                onChange={({ detail }) => setFormat((detail.selectedOption.value as "json" | "yaml") || "yaml")}
                options={[
                  { label: "YAML", value: "yaml" },
                  { label: "JSON", value: "json" },
                ]}
              />
            </FormField>
          </ColumnLayout>
          {exportPreview && (
            <FormField label="Export Preview">
              <Textarea value={exportPreview} readOnly rows={8} />
            </FormField>
          )}
        </SpaceBetween>
      </Container>

      <Container
        header={
          <Header
            variant="h2"
            description="Every imported scenario is strictly validated against the Capability Registry and Terraform HCL allowlist. Curated scenarios cannot be overwritten."
          >
            Import Scenario Pack
          </Header>
        }
      >
        <SpaceBetween size="m">
          <FormField label="Upload Pack File (.json, .yaml, .yml)">
            <input type="file" accept=".json,.yaml,.yml" onChange={handleFileChange} />
          </FormField>
          <FormField label="Pack Content (or single standalone scenario YAML)">
            <Textarea
              value={importText}
              onChange={({ detail }) => setImportText(detail.value)}
              rows={10}
              placeholder="Paste aws-arena/pack/v1 JSON/YAML or a single scenario YAML..."
            />
          </FormField>
          <ColumnLayout columns={2}>
            <FormField label="Format">
              <Select
                selectedOption={{ label: importFormat ? importFormat.toUpperCase() : "Auto-detect", value: importFormat }}
                onChange={({ detail }) => setImportFormat((detail.selectedOption.value as "" | "json" | "yaml") || "")}
                options={[
                  { label: "Auto-detect", value: "" },
                  { label: "YAML", value: "yaml" },
                  { label: "JSON", value: "json" },
                ]}
              />
            </FormField>
            <Box padding={{ top: "l" }}>
              <Checkbox checked={overwrite} onChange={({ detail }) => setOverwrite(detail.checked)}>
                Overwrite existing custom scenarios
              </Checkbox>
            </Box>
          </ColumnLayout>
          <SpaceBetween direction="horizontal" size="s">
            <Button loading={importing} onClick={() => runImport(true)}>
              Validate (Dry Run)
            </Button>
            <Button variant="primary" loading={importing} onClick={() => runImport(false)}>
              Import Pack
            </Button>
          </SpaceBetween>
          {importResult && (
            <Alert
              type={(importResult.errors?.length ?? 0) > 0 ? ((importResult.imported?.length ?? 0) > 0 ? "warning" : "error") : "success"}
              header={`${importResult.dry_run ? "Dry-run validation" : "Import"} complete — ${importResult.imported?.length ?? 0} ${importResult.dry_run ? "valid" : "imported"} / ${importResult.total} total`}
            >
              <SpaceBetween size="xs">
                {(importResult.imported?.length ?? 0) > 0 && (
                  <Box>
                    <strong>{importResult.dry_run ? "Ready to import" : "Imported"}:</strong>{" "}
                    {importResult.imported.join(", ")}
                  </Box>
                )}
                {(importResult.skipped?.length ?? 0) > 0 && (
                  <Box>
                    <strong>Skipped:</strong>{" "}
                    {importResult.skipped!.map((s) => `${s.id} (${s.reason})`).join("; ")}
                  </Box>
                )}
                {(importResult.errors?.length ?? 0) > 0 && (
                  <Box>
                    <strong>Errors:</strong>{" "}
                    {importResult.errors!.map((e) => `${e.id}: ${e.reason}`).join("; ")}
                  </Box>
                )}
              </SpaceBetween>
            </Alert>
          )}
        </SpaceBetween>
      </Container>
    </SpaceBetween>
  );
}
