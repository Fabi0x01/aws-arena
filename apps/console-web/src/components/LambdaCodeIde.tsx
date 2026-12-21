import { useEffect, useMemo, useRef, useState, type KeyboardEvent } from "react";
import Alert from "@cloudscape-design/components/alert";
import Button from "@cloudscape-design/components/button";
import CopyToClipboard from "@cloudscape-design/components/copy-to-clipboard";
import FormField from "@cloudscape-design/components/form-field";
import Input from "@cloudscape-design/components/input";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import CodeView from "@cloudscape-design/code-view/code-view";
import jsonHighlight from "@cloudscape-design/code-view/highlight/json";
import jsHighlight from "@cloudscape-design/code-view/highlight/javascript";
import pyHighlight from "@cloudscape-design/code-view/highlight/python";
import shHighlight from "@cloudscape-design/code-view/highlight/sh";
import tsHighlight from "@cloudscape-design/code-view/highlight/typescript";
import yamlHighlight from "@cloudscape-design/code-view/highlight/yaml";
import { inferCodeLanguage } from "./CodeEditorPanel";
import { prettyJson } from "../awsClient";

export interface LambdaIdeTestResult {
  status: number;
  body: string;
  functionError?: string;
  logResult?: string;
}

export interface LambdaCodeIdeProps {
  functionName: string;
  runtime?: string;
  files: Record<string, string>;
  serverFiles: Record<string, string>;
  activeFile: string;
  onSelectFile: (name: string) => void;
  onChangeFile: (name: string, content: string) => void;
  onAddFile: (name: string) => string | null;
  onDeleteFile: (name: string) => void;
  onDeploy: () => void;
  onQuickTest?: () => void;
  deployBusy?: boolean;
  testBusy?: boolean;
  truncated?: boolean;
  testResult?: LambdaIdeTestResult | null;
  logEvents?: Array<{ timestamp?: number; message?: string }>;
}

function getHighlightFn(language: string): ((code: string) => React.ReactNode) | undefined {
  switch (language.toLowerCase()) {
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

function fileBadgeInfo(filename: string, runtime?: string): { label: string; cls: string } {
  const f = filename.toLowerCase();
  if (f.endsWith(".py")) return { label: "PY", cls: "py" };
  if (f.endsWith(".ts") || f.endsWith(".tsx")) return { label: "TS", cls: "ts" };
  if (f.endsWith(".js") || f.endsWith(".mjs") || f.endsWith(".cjs") || f.endsWith(".jsx")) return { label: "JS", cls: "js" };
  if (f.endsWith(".json")) return { label: "{}", cls: "json" };
  if (f.endsWith(".yaml") || f.endsWith(".yml")) return { label: "YML", cls: "yaml" };
  if (f.endsWith(".sh") || f.endsWith("bootstrap")) return { label: "SH", cls: "sh" };
  const rt = (runtime || "").toLowerCase();
  if (rt.startsWith("python")) return { label: "PY", cls: "py" };
  if (rt.startsWith("node")) return { label: "JS", cls: "js" };
  return { label: "TXT", cls: "txt" };
}

export function LambdaCodeIde({
  functionName,
  runtime,
  files,
  serverFiles,
  activeFile,
  onSelectFile,
  onChangeFile,
  onAddFile,
  onDeleteFile,
  onDeploy,
  onQuickTest,
  deployBusy = false,
  testBusy = false,
  truncated = false,
  testResult,
  logEvents = [],
}: LambdaCodeIdeProps) {
  const [ideTheme, setIdeTheme] = useState<"dark" | "light">("dark");
  const [mode, setMode] = useState<"edit" | "preview">("edit");
  const [explorerOpen, setExplorerOpen] = useState(true);
  const [openTabs, setOpenTabs] = useState<string[]>([]);
  const [newFilename, setNewFilename] = useState("");
  const [newFileError, setNewFileError] = useState<string | null>(null);
  const [panelOpen, setPanelOpen] = useState(false);
  const [panelTab, setPanelTab] = useState<"results" | "logs">("results");
  const [cursorPos, setCursorPos] = useState<{ line: number; col: number }>({ line: 1, col: 1 });

  const gutterRef = useRef<HTMLDivElement | null>(null);
  const highlightRef = useRef<HTMLDivElement | null>(null);

  const sortedFiles = useMemo(() => Object.keys(files).sort(), [files]);
  const currentFile = activeFile && Object.prototype.hasOwnProperty.call(files, activeFile)
    ? activeFile
    : sortedFiles[0] || "";
  const currentContent = currentFile ? (files[currentFile] ?? "") : "";
  const currentLang = inferCodeLanguage(currentFile, runtime);
  const highlightFn = useMemo(() => getHighlightFn(currentLang), [currentLang]);
  const isPython = currentLang.toLowerCase() === "python";
  const indentUnit = isPython ? "    " : "  ";
  const lineCount = useMemo(() => (currentContent ? currentContent.split("\n").length : 1), [currentContent]);

  const hasAnyChanges = useMemo(
    () =>
      sortedFiles.some((f) => files[f] !== serverFiles[f]) ||
      Object.keys(serverFiles).some((f) => !Object.prototype.hasOwnProperty.call(files, f)),
    [sortedFiles, files, serverFiles],
  );

  // Keep open tabs in sync with existing files and active file
  useEffect(() => {
    setOpenTabs((prev) => {
      const valid = prev.filter((f) => Object.prototype.hasOwnProperty.call(files, f));
      if (currentFile && !valid.includes(currentFile)) {
        return [...valid, currentFile];
      }
      if (valid.length === 0 && sortedFiles[0]) {
        return [sortedFiles[0]];
      }
      return valid;
    });
  }, [currentFile, files, sortedFiles]);

  // Auto-open bottom panel when test results arrive
  useEffect(() => {
    if (testResult) {
      setPanelOpen(true);
      setPanelTab("results");
    }
  }, [testResult]);

  const updateCursorPos = (el: HTMLTextAreaElement) => {
    const before = el.value.slice(0, el.selectionStart || 0);
    const lines = before.split("\n");
    setCursorPos({ line: lines.length, col: (lines[lines.length - 1]?.length ?? 0) + 1 });
  };

  const handleKeyDown = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "s") {
      e.preventDefault();
      if (!deployBusy && sortedFiles.length > 0) {
        onDeploy();
      }
      return;
    }
    if (e.key !== "Tab" || e.shiftKey || !currentFile) return;
    e.preventDefault();
    const el = e.currentTarget;
    const start = el.selectionStart;
    const end = el.selectionEnd;
    const next = currentContent.slice(0, start) + indentUnit + currentContent.slice(end);
    onChangeFile(currentFile, next);
    requestAnimationFrame(() => {
      el.selectionStart = start + indentUnit.length;
      el.selectionEnd = start + indentUnit.length;
      updateCursorPos(el);
    });
  };

  const handleAdd = () => {
    const err = onAddFile(newFilename);
    if (err) {
      setNewFileError(err);
      return;
    }
    setNewFileError(null);
    setNewFilename("");
  };

  const handleCloseTab = (fname: string) => {
    setOpenTabs((prev) => {
      const next = prev.filter((f) => f !== fname);
      if (fname === currentFile && next.length > 0) {
        onSelectFile(next[next.length - 1]);
      }
      return next;
    });
  };

  return (
    <SpaceBetween size="s">
      {truncated && (
        <Alert type="warning" header="Some package files are hidden">
          This function contains binary, oversized, or additional files beyond the browser editor limit. Untouched hidden files are preserved on deploy unless explicitly deleted.
        </Alert>
      )}

      <div className={`aws-lambda-ide theme-${ideTheme}`} data-testid="lambda-ide" role="region" aria-label="Code source IDE">
        <div className="aws-lambda-ide-topbar">
          <div className="aws-lambda-ide-menubar">
            <span className="aws-lambda-ide-title">Code source</span>
            <span style={{ opacity: 0.75, fontSize: 11 }}>
              {hasAnyChanges ? "Unsaved changes — deploy to update function package." : "All files match the last deployed package."}
            </span>
          </div>
          <SpaceBetween direction="horizontal" size="xs" alignItems="center">
            <Button
              variant={mode === "edit" ? "primary" : "normal"}
              onClick={() => setMode("edit")}
              ariaLabel="Edit code"
            >
              Edit
            </Button>
            <Button
              variant={mode === "preview" ? "primary" : "normal"}
              onClick={() => setMode("preview")}
              ariaLabel="Preview highlighted code"
            >
              Preview
            </Button>
            <Button
              onClick={() => setIdeTheme((t) => (t === "dark" ? "light" : "dark"))}
              ariaLabel={`Switch IDE to ${ideTheme === "dark" ? "light" : "dark"} theme`}
            >
              {ideTheme === "dark" ? "Light IDE" : "Dark IDE"}
            </Button>
            <Button
              onClick={() => setPanelOpen((o) => !o)}
              ariaLabel="Toggle output panel"
            >
              Output
            </Button>
            {onQuickTest && (
              <Button
                loading={testBusy}
                onClick={() => {
                  setPanelOpen(true);
                  setPanelTab("results");
                  onQuickTest();
                }}
              >
                Run test
              </Button>
            )}
            <CopyToClipboard
              copyButtonAriaLabel="Copy code"
              copySuccessText="Copied"
              copyErrorText="Failed"
              textToCopy={currentContent}
              variant="icon"
            />
            <Button
              variant="primary"
              loading={deployBusy}
              disabled={sortedFiles.length === 0}
              onClick={onDeploy}
            >
              Deploy
            </Button>
          </SpaceBetween>
        </div>

        <div className={`aws-lambda-ide-body ${explorerOpen ? "" : "explorer-hidden"}`}>
          <div className="aws-lambda-ide-activity" aria-label="IDE activity bar">
            <button
              type="button"
              className={`aws-lambda-ide-act-btn ${explorerOpen ? "active" : ""}`}
              aria-label="Toggle Explorer"
              title="Explorer"
              onClick={() => setExplorerOpen((o) => !o)}
            >
              ▤
            </button>
            <button
              type="button"
              className={`aws-lambda-ide-act-btn ${panelOpen && panelTab === "results" ? "active" : ""}`}
              aria-label="Show execution results"
              title="Execution results"
              onClick={() => {
                setPanelOpen(true);
                setPanelTab("results");
              }}
            >
              ▷
            </button>
            <button
              type="button"
              className={`aws-lambda-ide-act-btn ${panelOpen && panelTab === "logs" ? "active" : ""}`}
              aria-label="Show CloudWatch logs"
              title="CloudWatch Logs"
              onClick={() => {
                setPanelOpen(true);
                setPanelTab("logs");
              }}
            >
              ≡
            </button>
          </div>

          {explorerOpen && (
            <div className="aws-lambda-ide-explorer" aria-label="Package files explorer">
              <div className="aws-lambda-ide-explorer-head">Explorer</div>
              <div className="aws-lambda-ide-folder">
                <span aria-hidden="true">▾</span>
                <span className="aws-mono">{functionName}</span>
              </div>
              <div className="aws-lambda-ide-files">
                {sortedFiles.length === 0 ? (
                  <div style={{ padding: 8, opacity: 0.7, fontSize: 12 }}>No files yet. Add one below.</div>
                ) : (
                  sortedFiles.map((fname) => {
                    const isActive = fname === currentFile;
                    const isDirty = files[fname] !== serverFiles[fname];
                    const badge = fileBadgeInfo(fname, runtime);
                    return (
                      <div key={fname} className={`aws-lambda-ide-file-row ${isActive ? "active" : ""}`}>
                        <button
                          type="button"
                          className="aws-lambda-ide-file-btn aws-mono"
                          onClick={() => onSelectFile(fname)}
                          aria-label={`${fname}${isDirty ? " (modified)" : ""}`}
                        >
                          <span className={`aws-lambda-ide-file-badge ${badge.cls}`} aria-hidden="true">
                            {badge.label}
                          </span>
                          <span style={{ overflow: "hidden", textOverflow: "ellipsis" }}>
                            {fname}{isDirty ? " •" : ""}
                          </span>
                        </button>
                        {sortedFiles.length > 1 && (
                          <Button
                            iconName="close"
                            variant="icon"
                            ariaLabel={`Delete ${fname}`}
                            onClick={() => onDeleteFile(fname)}
                          />
                        )}
                      </div>
                    );
                  })
                )}
              </div>
              <div className="aws-lambda-ide-addfile">
                <SpaceBetween size="xs">
                  <FormField errorText={newFileError || undefined}>
                    <Input
                      value={newFilename}
                      placeholder="utils.py"
                      ariaLabel="New file path"
                      onChange={({ detail }) => {
                        setNewFilename(detail.value);
                        if (newFileError) setNewFileError(null);
                      }}
                      onKeyDown={({ detail }) => {
                        if (detail.key === "Enter") handleAdd();
                      }}
                    />
                  </FormField>
                  <Button fullWidth onClick={handleAdd}>
                    Add file
                  </Button>
                </SpaceBetween>
              </div>
            </div>
          )}

          <div className="aws-lambda-ide-main">
            <div className="aws-lambda-ide-tabs" role="tablist" aria-label="Open files">
              {openTabs.map((fname) => {
                const isActive = fname === currentFile;
                const isDirty = files[fname] !== serverFiles[fname];
                const badge = fileBadgeInfo(fname, runtime);
                return (
                  <div
                    key={fname}
                    className={`aws-lambda-ide-tab aws-mono ${isActive ? "active" : ""}`}
                    role="tab"
                    tabIndex={0}
                    aria-selected={isActive}
                    onClick={() => onSelectFile(fname)}
                    onKeyDown={(e) => {
                      if (e.key === "Enter" || e.key === " ") {
                        e.preventDefault();
                        onSelectFile(fname);
                      }
                    }}
                  >
                    <span className={`aws-lambda-ide-file-badge ${badge.cls}`} aria-hidden="true">
                      {badge.label}
                    </span>
                    <span>{fname}{isDirty ? " •" : ""}</span>
                    {openTabs.length > 1 && (
                      <button
                        type="button"
                        className="aws-lambda-ide-tab-close"
                        aria-label={`Close tab ${fname}`}
                        onClick={(e) => {
                          e.stopPropagation();
                          handleCloseTab(fname);
                        }}
                      >
                        ×
                      </button>
                    )}
                  </div>
                );
              })}
            </div>

            {mode === "preview" ? (
              <div style={{ maxHeight: 460, overflow: "auto", background: "#ffffff", color: "#0f141a" }}>
                <CodeView
                  content={currentContent}
                  highlight={highlightFn}
                  lineNumbers
                  ariaLabel={currentFile ? `Preview of ${currentFile}` : "Code preview"}
                  i18nStrings={{
                    lineNumberLabel: "Line number",
                    codeLabel: "Code",
                  }}
                />
              </div>
            ) : (
              <div className="aws-lambda-ide-editor-wrap">
                <div ref={gutterRef} aria-hidden="true" className="aws-lambda-ide-gutter aws-mono">
                  {Array.from({ length: lineCount }, (_, idx) => (
                    <div key={idx}>{idx + 1}</div>
                  ))}
                </div>
                <div className="aws-lambda-ide-surface">
                  <div ref={highlightRef} className="aws-lambda-ide-highlight" aria-hidden="true">
                    <pre>{highlightFn ? highlightFn(`${currentContent}\n`) : `${currentContent}\n`}</pre>
                  </div>
                  <textarea
                    aria-label="Code editor"
                    className="aws-lambda-ide-textarea aws-code-editor"
                    value={currentContent}
                    onChange={(e) => {
                      if (!currentFile) return;
                      onChangeFile(currentFile, e.target.value);
                      updateCursorPos(e.currentTarget);
                    }}
                    onKeyDown={handleKeyDown}
                    onClick={(e) => updateCursorPos(e.currentTarget)}
                    onKeyUp={(e) => updateCursorPos(e.currentTarget)}
                    onScroll={(e) => {
                      if (gutterRef.current) gutterRef.current.scrollTop = e.currentTarget.scrollTop;
                      if (highlightRef.current) {
                        highlightRef.current.scrollTop = e.currentTarget.scrollTop;
                        highlightRef.current.scrollLeft = e.currentTarget.scrollLeft;
                      }
                    }}
                    spellCheck={false}
                    style={{ tabSize: isPython ? 4 : 2 }}
                  />
                </div>
              </div>
            )}

            {panelOpen && (
              <div className="aws-lambda-ide-panel" data-testid="lambda-ide-output">
                <div className="aws-lambda-ide-panel-head">
                  <div>
                    <button
                      type="button"
                      className={`aws-lambda-ide-panel-tab ${panelTab === "results" ? "active" : ""}`}
                      onClick={() => setPanelTab("results")}
                    >
                      Execution results
                    </button>
                    <button
                      type="button"
                      className={`aws-lambda-ide-panel-tab ${panelTab === "logs" ? "active" : ""}`}
                      onClick={() => setPanelTab("logs")}
                    >
                      CloudWatch Logs ({logEvents.length})
                    </button>
                  </div>
                  <button
                    type="button"
                    className="aws-lambda-ide-tab-close"
                    aria-label="Close output panel"
                    onClick={() => setPanelOpen(false)}
                  >
                    ×
                  </button>
                </div>
                <div className="aws-lambda-ide-panel-body">
                  {panelTab === "results" ? (
                    testResult ? (
                      <SpaceBetween size="xs">
                        <StatusIndicator type={testResult.functionError ? "error" : "success"}>
                          {testResult.functionError ? `Error (${testResult.functionError})` : `Succeeded (HTTP ${testResult.status})`}
                        </StatusIndicator>
                        <pre className="aws-mono" style={{ margin: 0, whiteSpace: "pre-wrap" }}>
                          {prettyJson(testResult.body)}
                        </pre>
                        {testResult.logResult && (
                          <pre className="aws-mono" style={{ margin: 0, opacity: 0.85, whiteSpace: "pre-wrap" }}>
                            {testResult.logResult}
                          </pre>
                        )}
                      </SpaceBetween>
                    ) : (
                      <span style={{ opacity: 0.75 }}>Click &quot;Run test&quot; to invoke the function and inspect live output here.</span>
                    )
                  ) : logEvents.length === 0 ? (
                    <span style={{ opacity: 0.75 }}>No CloudWatch log events recorded yet.</span>
                  ) : (
                    <div className="aws-mono" style={{ display: "flex", flexDirection: "column", gap: 4 }}>
                      {logEvents.slice(-50).map((ev, idx) => (
                        <div key={`${ev.timestamp ?? idx}-${idx}`}>
                          <span style={{ opacity: 0.6 }}>{ev.timestamp ? new Date(ev.timestamp).toISOString() : "—"}</span>{" "}
                          <span>{ev.message}</span>
                        </div>
                      ))}
                    </div>
                  )}
                </div>
              </div>
            )}
          </div>
        </div>

        <div className="aws-lambda-ide-statusbar">
          <div className="aws-lambda-ide-status-group">
            <span>$LATEST</span>
            <span>{hasAnyChanges ? "Modified" : "Deployed"}</span>
            <span>{sortedFiles.length} {sortedFiles.length === 1 ? "file" : "files"}</span>
          </div>
          <div className="aws-lambda-ide-status-group">
            <span>Ln {cursorPos.line}, Col {cursorPos.col}</span>
            <span>Spaces: {isPython ? 4 : 2}</span>
            <span>UTF-8</span>
            <span>{currentLang}</span>
          </div>
        </div>
      </div>
    </SpaceBetween>
  );
}
