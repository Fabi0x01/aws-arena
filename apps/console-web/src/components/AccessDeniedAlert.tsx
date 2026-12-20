import Alert from "@cloudscape-design/components/alert";
import Button from "@cloudscape-design/components/button";
import SpaceBetween from "@cloudscape-design/components/space-between";
import { parseDecodedAccessDenied } from "../awsClient";
import { useConsole } from "../context/ConsoleContext";

function formatErrorEntry(key: string | null, rawText: string) {
  const decoded = parseDecodedAccessDenied(rawText);
  if (decoded) {
    return (
      <div key={key ?? rawText} style={{ display: "flex", flexDirection: "column", gap: 2 }}>
        {key ? <strong>{key}</strong> : null}
        <div>
          <strong>Action:</strong> {decoded.action || "—"}
          {decoded.resource ? (
            <>
              {" · "}
              <strong>Resource:</strong> <span className="aws-mono">{decoded.resource}</span>
            </>
          ) : null}
        </div>
        <div>
          {decoded.source ? (
            <>
              <strong>Source:</strong> {decoded.source}
              {" · "}
            </>
          ) : null}
          <strong>Reason:</strong> {decoded.reason || "Access denied"}
        </div>
      </div>
    );
  }
  const compact = rawText.length > 280 ? `${rawText.slice(0, 280)}…` : rawText;
  return (
    <div key={key ?? compact}>
      {key ? (
        <>
          <strong>{key}:</strong>{" "}
        </>
      ) : null}
      <span>{compact}</span>
    </div>
  );
}

export function AccessDeniedAlert({
  error,
  errors,
  header,
}: {
  error?: unknown;
  errors?: Record<string, string>;
  header?: string;
}) {
  const { navigate } = useConsole();

  const entries: Array<{ key: string | null; text: string }> = [];
  if (error) {
    const text = error instanceof Error ? error.message : String(error);
    if (text.trim()) entries.push({ key: null, text });
  }
  if (errors) {
    for (const [k, v] of Object.entries(errors)) {
      if (typeof v === "string" && v.trim()) {
        entries.push({ key: k, text: v });
      }
    }
  }
  if (entries.length === 0) return null;

  const hasDecoded = entries.some((e) => Boolean(parseDecodedAccessDenied(e.text)));
  const isPartial = !error && entries.length > 0;
  const alertHeader =
    header ?? (hasDecoded ? "Access denied" : isPartial ? "Some resources could not be loaded" : "Request failed");

  return (
    <Alert
      type={isPartial ? "warning" : "error"}
      header={alertHeader}
      action={
        hasDecoded ? (
          <Button onClick={() => navigate("iam", "sts")}>Decode in STS Decoder</Button>
        ) : undefined
      }
    >
      <SpaceBetween size="xs">
        {entries.map((e) => formatErrorEntry(e.key, e.text))}
      </SpaceBetween>
    </Alert>
  );
}
