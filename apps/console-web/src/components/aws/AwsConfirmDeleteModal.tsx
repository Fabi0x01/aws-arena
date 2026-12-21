import { useEffect, useState, type ReactNode } from "react";
import Alert from "@cloudscape-design/components/alert";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import FormField from "@cloudscape-design/components/form-field";
import Input from "@cloudscape-design/components/input";
import Modal from "@cloudscape-design/components/modal";
import SpaceBetween from "@cloudscape-design/components/space-between";

export interface AwsConfirmDeleteModalProps {
  visible: boolean;
  title: string;
  resourceType: string;
  resourceNames: string[];
  confirmWord?: string;
  warningMessage?: ReactNode;
  confirmLabel?: string;
  loading?: boolean;
  onDismiss: () => void;
  onConfirm: () => void;
}

export function AwsConfirmDeleteModal({
  visible,
  title,
  resourceType,
  resourceNames,
  confirmWord = "delete",
  warningMessage,
  confirmLabel = "Delete",
  loading = false,
  onDismiss,
  onConfirm,
}: AwsConfirmDeleteModalProps) {
  const [inputValue, setInputValue] = useState("");

  useEffect(() => {
    if (visible) {
      setInputValue("");
    }
  }, [visible]);

  const isConfirmed = inputValue === confirmWord;
  const countLabel =
    resourceNames.length === 1
      ? `this ${resourceType}`
      : `these ${resourceNames.length} ${resourceType}s`;

  const handleSubmit = () => {
    if (isConfirmed && !loading) {
      onConfirm();
    }
  };

  return (
    <Modal
      visible={visible}
      onDismiss={onDismiss}
      header={title}
      closeAriaLabel="Close modal"
      footer={
        <Box float="right">
          <SpaceBetween direction="horizontal" size="xs">
            <Button variant="link" onClick={onDismiss} disabled={loading}>
              Cancel
            </Button>
            <Button
              variant="primary"
              disabled={!isConfirmed}
              loading={loading}
              onClick={handleSubmit}
            >
              {confirmLabel}
            </Button>
          </SpaceBetween>
        </Box>
      }
    >
      <SpaceBetween size="m">
        <Alert type="warning">
          {warningMessage ??
            `Are you sure you want to delete ${countLabel}? This action cannot be undone.`}
        </Alert>

        {resourceNames.length > 0 ? (
          <Box>
            <Box variant="strong" padding={{ bottom: "xxs" }}>
              {resourceNames.length === 1 ? "Resource" : `Resources (${resourceNames.length})`}
            </Box>
            <ul style={{ margin: "4px 0 0", paddingLeft: 20 }}>
              {resourceNames.map((name, idx) => (
                <li key={`${name}-${idx}`}>
                  <span className="aws-mono">{name}</span>
                </li>
              ))}
            </ul>
          </Box>
        ) : null}

        <FormField
          label={
            <>
              To confirm deletion, type <strong>{confirmWord}</strong> in the field.
            </>
          }
        >
          <Input
            value={inputValue}
            placeholder={confirmWord}
            ariaLabel={`Type ${confirmWord} to confirm deletion`}
            onChange={({ detail }) => setInputValue(detail.value)}
            onKeyDown={({ detail }) => {
              if (detail.key === "Enter" && isConfirmed && !loading) {
                onConfirm();
              }
            }}
          />
        </FormField>
      </SpaceBetween>
    </Modal>
  );
}
