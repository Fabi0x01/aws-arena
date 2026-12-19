import { useState } from "react";
import Alert from "@cloudscape-design/components/alert";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import FormField from "@cloudscape-design/components/form-field";
import Input from "@cloudscape-design/components/input";
import Modal from "@cloudscape-design/components/modal";
import SpaceBetween from "@cloudscape-design/components/space-between";
import type { AccountOption } from "../api";

interface SwitchRoleModalProps {
  visible: boolean;
  accounts?: AccountOption[];
  onDismiss: () => void;
  onSwitched: (principalARN: string) => void;
}

export function SwitchRoleModal({ visible, accounts = [], onDismiss, onSwitched }: SwitchRoleModalProps) {
  const [roleArn, setRoleArn] = useState("");
  const [sessionName, setSessionName] = useState("console-user");
  const [externalId, setExternalId] = useState("");
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);

  const handleSubmit = async () => {
    setError("");
    setLoading(true);
    try {
      const res = await fetch("/api/console/switch-role", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          role_arn: roleArn.trim(),
          session_name: sessionName.trim(),
          external_id: externalId.trim(),
        }),
      });
      const data = await res.json();
      if (!res.ok) {
        setError(data?.error || `HTTP ${res.status}`);
        return;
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
                  onClick={() => setRoleArn(`arn:aws:iam::${a.id}:role/${a.role}`)}
                >
                  {a.name} ({a.id})
                </Button>
              ))}
            </SpaceBetween>
          </FormField>
        )}
        <FormField label="Role ARN">
          <Input value={roleArn} onChange={({ detail }) => setRoleArn(detail.value)} placeholder="arn:aws:iam::111111111111:role/ReadRole" />
        </FormField>
        <FormField label="Session Name">
          <Input value={sessionName} onChange={({ detail }) => setSessionName(detail.value)} />
        </FormField>
        <FormField label="External ID (optional)">
          <Input value={externalId} onChange={({ detail }) => setExternalId(detail.value)} />
        </FormField>
      </SpaceBetween>
    </Modal>
  );
}
