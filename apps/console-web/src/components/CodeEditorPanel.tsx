import { useMemo, useRef, useState, type KeyboardEvent } from "react";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import CopyToClipboard from "@cloudscape-design/components/copy-to-clipboard";
import SpaceBetween from "@cloudscape-design/components/space-between";
import CodeView from "@cloudscape-design/code-view/code-view";
import jsonHighlight from "@cloudscape-design/code-view/highlight/json";
import jsHighlight from "@cloudscape-design/code-view/highlight/javascript";
import pyHighlight from "@cloudscape-design/code-view/highlight/python";
import shHighlight from "@cloudscape-design/code-view/highlight/sh";
import tsHighlight from "@cloudscape-design/code-view/highlight/typescript";
import yamlHighlight from "@cloudscape-design/code-view/highlight/yaml";
import {
  colorBackgroundContainerContent,
  colorBackgroundContainerHeader,
  colorBorderDividerDefault,
  colorTextBodyDefault,
  colorTextBodySecondary,
} from "@cloudscape-design/design-tokens";

export interface CodeEditorPanelProps {
  value: string;
  language?: string;
  onChange?: (value: string) => void;
  readOnly?: boolean;
  filename?: string;
  rows?: number;
  ariaLabel?: string;
}

export function inferCodeLanguage(filename?: string, runtime?: string): string {
  const f = (filename || "").toLowerCase();
  if (f.endsWith(".py")) return "python";
  if (f.endsWith(".ts") || f.endsWith(".tsx")) return "typescript";
  if (f.endsWith(".js") || f.endsWith(".mjs") || f.endsWith(".cjs") || f.endsWith(".jsx")) return "javascript";
  if (f.endsWith(".json")) return "json";
  if (f.endsWith(".yaml") || f.endsWith(".yml")) return "yaml";
  if (f.endsWith(".sh") || f.endsWith("bootstrap")) return "sh";

  const rt = (runtime || "").toLowerCase();
  if (rt.startsWith("node")) return "javascript";
  if (rt.startsWith("python")) return "python";
  if (rt.startsWith("provided")) return "sh";
  return "text";
}

function getHighlightFn(language?: string): ((code: string) => React.ReactNode) | undefined {
  switch ((language || "").toLowerCase()) {
    case "python":
    case "py":
      return pyHighlight;
    case "javascript":
    case "js":
    case "mjs":
    case "cjs":
      return jsHighlight;
    case "typescript":
    case "ts":
      return tsHighlight;
    case "json":
      return jsonHighlight;
    case "yaml":
    case "yml":
      return yamlHighlight;
    case "sh":
    case "bash":
    case "shell":
      return shHighlight;
    default:
      return undefined;
  }
}

export function CodeEditorPanel({
  value,
  language = "python",
  onChange,
  readOnly = false,
  filename,
  rows = 16,
  ariaLabel,
}: CodeEditorPanelProps) {
  const [mode, setMode] = useState<"edit" | "preview">(readOnly ? "preview" : "edit");
  const gutterRef = useRef<HTMLDivElement | null>(null);
  const effectiveMode = readOnly ? "preview" : mode;
  const lineCount = useMemo(() => (value ? value.split("\n").length : 1), [value]);
  const highlight = useMemo(() => getHighlightFn(language), [language]);
  const langLower = language.toLowerCase();
  const isPython = langLower === "python" || langLower === "py";
  const indentUnit = isPython ? "    " : "  ";

  const handleKeyDown = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    if (e.key !== "Tab" || e.shiftKey || !onChange) return;
    e.preventDefault();
    const el = e.currentTarget;
    const start = el.selectionStart;
    const end = el.selectionEnd;
    const next = value.slice(0, start) + indentUnit + value.slice(end);
    onChange(next);
    requestAnimationFrame(() => {
      el.selectionStart = start + indentUnit.length;
      el.selectionEnd = start + indentUnit.length;
    });
  };

  return (
    <div
      style={{
        border: `1px solid ${colorBorderDividerDefault}`,
        borderRadius: 8,
        overflow: "hidden",
        background: colorBackgroundContainerContent,
      }}
    >
      <div
        style={{
          display: "flex",
          alignItems: "center",
          justifyContent: "space-between",
          gap: 12,
          padding: "6px 12px",
          background: colorBackgroundContainerHeader,
          borderBottom: `1px solid ${colorBorderDividerDefault}`,
        }}
      >
        <SpaceBetween direction="horizontal" size="xs" alignItems="center">
          {filename && (
            <Box variant="span" fontWeight="bold" className="aws-mono">
              {filename}
            </Box>
          )}
          <span style={{ fontSize: 12, color: colorTextBodySecondary }}>
            {language} · {lineCount} {lineCount === 1 ? "line" : "lines"}
          </span>
        </SpaceBetween>
        <SpaceBetween direction="horizontal" size="xs" alignItems="center">
          {!readOnly && (
            <Button
              variant={effectiveMode === "edit" ? "primary" : "normal"}
              onClick={() => setMode("edit")}
              ariaLabel="Edit code"
            >
              Edit
            </Button>
          )}
          {!readOnly && (
            <Button
              variant={effectiveMode === "preview" ? "primary" : "normal"}
              onClick={() => setMode("preview")}
              ariaLabel="Preview highlighted code"
            >
              Preview
            </Button>
          )}
          <CopyToClipboard
            copyButtonAriaLabel="Copy code"
            copySuccessText="Copied"
            copyErrorText="Failed"
            textToCopy={value}
            variant="icon"
          />
        </SpaceBetween>
      </div>

      {effectiveMode === "preview" ? (
        <div style={{ maxHeight: 480, overflow: "auto" }}>
          <CodeView
            content={value}
            highlight={highlight}
            lineNumbers
            ariaLabel={ariaLabel || (filename ? `Preview of ${filename}` : "Code preview")}
            i18nStrings={{
              lineNumberLabel: "Line number",
              codeLabel: "Code",
            }}
          />
        </div>
      ) : (
        <div style={{ display: "flex", alignItems: "stretch" }}>
          <div
            ref={gutterRef}
            aria-hidden="true"
            className="aws-mono"
            style={{
              padding: "10px 8px",
              minWidth: 40,
              textAlign: "right",
              userSelect: "none",
              fontSize: 12,
              lineHeight: 1.5,
              overflow: "hidden",
              color: colorTextBodySecondary,
              background: colorBackgroundContainerHeader,
              borderRight: `1px solid ${colorBorderDividerDefault}`,
            }}
          >
            {Array.from({ length: lineCount }, (_, idx) => (
              <div key={idx}>{idx + 1}</div>
            ))}
          </div>
          <textarea
            aria-label={ariaLabel || (filename ? `Code editor for ${filename}` : "Code editor")}
            className="aws-mono aws-code-editor"
            rows={rows}
            value={value}
            onChange={(e) => onChange?.(e.target.value)}
            onKeyDown={handleKeyDown}
            onScroll={(e) => {
              if (gutterRef.current) {
                gutterRef.current.scrollTop = e.currentTarget.scrollTop;
              }
            }}
            spellCheck={false}
            style={{
              flex: 1,
              width: "100%",
              padding: "10px 12px",
              border: "none",
              outline: "none",
              resize: "vertical",
              fontSize: 13,
              lineHeight: 1.5,
              background: colorBackgroundContainerContent,
              color: colorTextBodyDefault,
              fontFamily: "var(--aws-mono-font, ui-monospace, SFMono-Regular, Menlo, monospace)",
              tabSize: isPython ? 4 : 2,
            }}
          />
        </div>
      )}
    </div>
  );
}
