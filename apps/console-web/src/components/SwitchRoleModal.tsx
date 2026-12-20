import { useState } from "react";
import Alert from "@cloudscape-design/components/alert";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import FormField from "@cloudscape-design/components/form-field";
import Input from "@cloudscape-design/components/input";
import Modal from "@cloudscape-design/components/modal";
import SpaceBetween from "@cloudscape-design/components/space-between";
import Textarea from "@cloudscape-design/components/textarea";
import {
  colorBorderControlDefault,
  colorBorderDividerDefault,
} from "@cloudscape-design/design-tokens";
import {
  ACCOUNT_COLOR_OPTIONS,
  switchRole,
  type AccountOption,
  type ConsoleAccountColor,
  type RoleHistoryEntry,
} from "../api";
import { useOptionalConsole } from "../context/ConsoleContext";

interface SwitchRoleModalProps {
  visible: boolean;
  accounts?: AccountOption[];
  onDismiss: () => void;
  onSwitched: (principalARN: string) => void;
}

const MIN_DURATION_SEC = 900;
const MAX_DURATION_SEC = 43200;

function parseArnAccount(arn: string): string {
  const parts = arn.split(":");
  return parts.length >= 5 ? parts[4] : "";
}

export function SwitchRoleModal({ visible, accounts = [], onDismiss, onSwitched }: SwitchRoleModalProps) {
  const consoleCtx = useOptionalConsole();
  const [inputMode, setInputMode] = useState<"arn" | "parts">("arn");
  const [roleArn, setRoleArn] = useState("");
  const [accountId, setAccountId] = useState("");
  const [roleName, setRoleName] = useState("");
  const [displayName, setDisplayName] = useState("");
  const [color, setColor] = useState<ConsoleAccountColor>("orange");
  const [sessionName, setSessionName] = useState("console-user");
  const [externalId, setExternalId] = useState("");
  const [durationStr, setDurationStr] = useState("3600");
  const [sessionPolicy, setSessionPolicy] = useState("");
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);

  const resolveTargetArn = (): string => {
    if (inputMode === "parts") {
      const cleanAcct = accountId.replace(/\D/g, "");
      const cleanRole = roleName.trim();
      if (!/^\d{12}$/.test(cleanAcct) || !cleanRole) return "";
      return `arn:aws:iam::${cleanAcct}:role/${cleanRole}`;
    }
    return roleArn.trim();
  };

  const handleSubmit = async () => {
    setError("");
    if (inputMode === "parts" && !/^\d{12}$/.test(accountId.replace(/\D/g, ""))) {
      setError("Account ID must be a 12-digit number.");
      return;
    }
    const targetArn = resolveTargetArn();
    if (!targetArn) {
      setError(inputMode === "parts" ? "Account ID and Role Name are required." : "Role ARN is required.");
      return;
    }

    const parsedDuration = Number(durationStr);
    if (!Number.isFinite(parsedDuration) || parsedDuration < MIN_DURATION_SEC || parsedDuration > MAX_DURATION_SEC) {
      setError(`Session duration must be between ${MIN_DURATION_SEC} and ${MAX_DURATION_SEC} seconds.`);
      return;
    }

    const trimmedPolicy = sessionPolicy.trim();
    if (trimmedPolicy) {
      let parsed: unknown;
      try {
        parsed = JSON.parse(trimmedPolicy);
      } catch (e) {
        setError(`Invalid Session Policy JSON: ${e instanceof Error ? e.message : String(e)}`);
        return;
      }
      if (parsed === null || typeof parsed !== "object" || Array.isArray(parsed)) {
        setError("Session Policy must be a valid JSON object.");
        return;
      }
    }

    setLoading(true);
    try {
      const data = await switchRole(
        targetArn,
        sessionName.trim(),
        externalId.trim(),
        false,
        trimmedPolicy,
        Math.round(parsedDuration),
      );
      if (consoleCtx) {
        const resolvedAccountId = data.account_id || accountId.replace(/\D/g, "") || parseArnAccount(targetArn);
        const entry: RoleHistoryEntry = {
          role_arn: targetArn,
          account_id: resolvedAccountId,
          display_name: displayName.trim() || undefined,
          color,
        };
        const nextHistory = [
          entry,
          ...consoleCtx.preferences.role_history.filter((h) => h.role_arn !== targetArn),
        ].slice(0, 10);
        const patch: Parameters<typeof consoleCtx.updatePreferences>[0] = {
          role_history: nextHistory,
        };
        if (resolvedAccountId && color !== "none") {
          patch.account_colors = { [resolvedAccountId]: color };
        }
        consoleCtx.updatePreferences(patch);
      }
      onSwitched(data.principal_arn);
      onDismiss();
    } catch (e) {
      setError(e instanceof Error ? e.message : "Switch role request failed");
    } finally {
      setLoading(false);
    }
  };

  return (
    <Modal
      visible={visible}
      onDismiss={onDismiss}
      header="Switch Role (sts:AssumeRole)"
      footer={
        <Box float="right">
          <SpaceBetween direction="horizontal" size="xs">
            <Button variant="link" onClick={onDismiss}>
              Cancel
            </Button>
            <Button variant="primary" loading={loading} onClick={handleSubmit}>
              Switch Role
            </Button>
          </SpaceBetween>
        </Box>
      }
    >
      <SpaceBetween size="m">
        {error && <Alert type="error">{error}</Alert>}
        {accounts.length > 0 && (
          <FormField label="Quick-fill member account">
            <SpaceBetween direction="horizontal" size="xs">
              {accounts.map((a) => (
                <Button
                  key={a.id}
                  onClick={() => {
                    setAccountId(a.id);
                    setRoleName(a.role);
                    setRoleArn(`arn:aws:iam::${a.id}:role/${a.role}`);
                    if (!displayName) setDisplayName(a.name);
                  }}
                >
                  {a.name} ({a.id})
                </Button>
              ))}
            </SpaceBetween>
          </FormField>
        )}

        <FormField label="Input mode">
          <SpaceBetween direction="horizontal" size="xs">
            <Button
              variant={inputMode === "arn" ? "primary" : "normal"}
              onClick={() => setInputMode("arn")}
            >
              Full Role ARN
            </Button>
            <Button
              variant={inputMode === "parts" ? "primary" : "normal"}
              onClick={() => setInputMode("parts")}
            >
              Account ID + Role Name
            </Button>
          </SpaceBetween>
        </FormField>

        {inputMode === "arn" ? (
          <FormField label="Role ARN">
            <Input
              value={roleArn}
              onChange={({ detail }) => setRoleArn(detail.value)}
              placeholder="arn:aws:iam::111111111111:role/ReadRole"
            />
          </FormField>
        ) : (
          <SpaceBetween size="s">
            <FormField label="Account ID">
              <Input
                value={accountId}
                onChange={({ detail }) => setAccountId(detail.value)}
                placeholder="123456789012"
              />
            </FormField>
            <FormField label="Role Name">
              <Input
                value={roleName}
                onChange={({ detail }) => setRoleName(detail.value)}
                placeholder="OrganizationAccountAccessRole"
              />
            </FormField>
          </SpaceBetween>
        )}

        <FormField label="Display Name (optional)">
          <Input
            value={displayName}
            onChange={({ detail }) => setDisplayName(detail.value)}
            placeholder="Production Admin"
          />
        </FormField>

        <FormField label="Color">
          <div style={{ display: "flex", flexWrap: "wrap", gap: 6 }} role="radiogroup" aria-label="Role swatch color">
            {ACCOUNT_COLOR_OPTIONS.map((opt) => {
              const selected = color === opt.value;
              return (
                <button
                  key={opt.value}
                  type="button"
                  role="radio"
                  aria-checked={selected}
                  aria-label={opt.label}
                  title={opt.label}
                  onClick={() => setColor(opt.value)}
                  style={{
                    width: 24,
                    height: 24,
                    borderRadius: 4,
                    cursor: "pointer",
                    backgroundColor: opt.value === "none" ? "transparent" : opt.hex,
                    border: selected
                      ? "2px solid #0972d3"
                      : opt.value === "none"
                        ? `1px dashed ${colorBorderControlDefault}`
                        : `1px solid ${colorBorderDividerDefault}`,
                    boxShadow: selected ? "0 0 0 2px rgba(9,114,211,0.3)" : "none",
                  }}
                />
              );
            })}
          </div>
        </FormField>

        <FormField label="Session Name">
          <Input value={sessionName} onChange={({ detail }) => setSessionName(detail.value)} />
        </FormField>

        <FormField label="Session Duration (seconds)" description={`Between ${MIN_DURATION_SEC} and ${MAX_DURATION_SEC} seconds.`}>
          <Input
            type="number"
            value={durationStr}
            onChange={({ detail }) => setDurationStr(detail.value)}
          />
        </FormField>

        <FormField label="External ID (optional)">
          <Input value={externalId} onChange={({ detail }) => setExternalId(detail.value)} />
        </FormField>

        <FormField
          label="Session Policy JSON (optional)"
          description="Inline IAM policy document to restrict permissions for this assumed session."
        >
          <Textarea
            rows={4}
            className="aws-code-editor"
            value={sessionPolicy}
            onChange={({ detail }) => setSessionPolicy(detail.value)}
            placeholder='{"Version":"2012-10-17","Statement":[...]}'
          />
        </FormField>
      </SpaceBetween>
    </Modal>
  );
}
