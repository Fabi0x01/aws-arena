import type { ReactNode } from "react";
import Alert from "@cloudscape-design/components/alert";
import Button from "@cloudscape-design/components/button";
import Form from "@cloudscape-design/components/form";
import Header from "@cloudscape-design/components/header";
import SpaceBetween from "@cloudscape-design/components/space-between";
import { useLayoutContentType } from "../../context/ConsoleContext";
import { ServiceIcon } from "../../icons/ServiceIcons";
import { AwsInfoLink } from "./AwsInfoLink";

export interface AwsCreatePageProps {
  title: string;
  description?: string;
  service?: string;
  view?: string;
  iconId?: string;
  submitLabel: string;
  cancelLabel?: string;
  loading?: boolean;
  submitDisabled?: boolean;
  errorText?: string;
  onCancel: () => void;
  onSubmit: () => void;
  summary?: ReactNode;
  children: ReactNode;
}

export function AwsCreatePage({
  title,
  description,
  service,
  view,
  iconId,
  submitLabel,
  cancelLabel = "Cancel",
  loading = false,
  submitDisabled = false,
  errorText,
  onCancel,
  onSubmit,
  summary,
  children,
}: AwsCreatePageProps) {
  useLayoutContentType("form");

  const formContent = (
    <Form
      header={
        <Header
          variant="h1"
          info={service ? <AwsInfoLink service={service} view={view} ariaLabel={`${title} info`} /> : undefined}
          description={description}
        >
          {iconId ? (
            <span className="aws-page-title-wrap">
              <ServiceIcon id={iconId} size="md" />
              <span>{title}</span>
            </span>
          ) : (
            title
          )}
        </Header>
      }
      errorText={errorText}
      actions={
        <SpaceBetween direction="horizontal" size="xs">
          <Button variant="link" onClick={onCancel} disabled={loading}>
            {cancelLabel}
          </Button>
          <Button
            variant="primary"
            loading={loading}
            disabled={submitDisabled}
            onClick={onSubmit}
          >
            {submitLabel}
          </Button>
        </SpaceBetween>
      }
    >
      <SpaceBetween size="l">
        {errorText && (
          <Alert type="error" header="Unable to submit">
            {errorText}
          </Alert>
        )}
        {children}
      </SpaceBetween>
    </Form>
  );

  if (!summary) {
    return formContent;
  }

  return (
    <div className="aws-create-grid">
      <div className="aws-create-main">{formContent}</div>
      <aside className="aws-create-summary-sticky">{summary}</aside>
    </div>
  );
}
