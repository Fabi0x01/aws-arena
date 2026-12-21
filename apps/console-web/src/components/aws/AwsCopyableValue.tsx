import type { ReactNode } from "react";
import CopyToClipboard from "@cloudscape-design/components/copy-to-clipboard";
import Link from "@cloudscape-design/components/link";

export interface AwsCopyableValueProps {
  value?: string | null;
  copyLabel?: string;
  monospace?: boolean;
  href?: string;
  onFollow?: () => void;
  children?: ReactNode;
}

export function AwsCopyableValue({
  value,
  copyLabel,
  monospace = true,
  href,
  onFollow,
  children,
}: AwsCopyableValueProps) {
  if (!value) {
    return <span>—</span>;
  }

  const labelContent = children ?? (
    <span className={monospace ? "aws-mono" : undefined}>{value}</span>
  );

  return (
    <span
      style={{
        display: "inline-flex",
        alignItems: "center",
        gap: 4,
        maxWidth: "100%",
      }}
    >
      <CopyToClipboard
        variant="icon"
        copyButtonAriaLabel={copyLabel ? `Copy ${copyLabel}` : `Copy ${value}`}
        copySuccessText="Copied"
        copyErrorText="Failed to copy"
        textToCopy={value}
      />
      {href || onFollow ? (
        <Link
          href={href}
          onFollow={(e) => {
            if (onFollow) {
              e.preventDefault();
              onFollow();
            }
          }}
        >
          {labelContent}
        </Link>
      ) : (
        labelContent
      )}
    </span>
  );
}
