import { useEffect, useRef, useState } from "react";
import Alert from "@cloudscape-design/components/alert";
import Badge from "@cloudscape-design/components/badge";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import ColumnLayout from "@cloudscape-design/components/column-layout";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import ProgressBar from "@cloudscape-design/components/progress-bar";
import RadioGroup from "@cloudscape-design/components/radio-group";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import StatusIndicator from "@cloudscape-design/components/status-indicator";
import Table from "@cloudscape-design/components/table";
import {
  fetchExamTracks,
  getExam,
  startExam,
  submitExam,
  type ExamAttemptSummary,
  type ExamDetailResponse,
  type TrackExamInfo,
} from "../api";

interface ExamSimulatorPanelProps {
  onLaunchScenario: (scenarioId: string) => void;
}

function formatMMSS(sec: number): string {
  const s = Math.max(0, sec);
  const m = Math.floor(s / 60);
  const r = s % 60;
  return `${String(m).padStart(2, "0")}:${String(r).padStart(2, "0")}`;
}

function formatVariantLabel(variant?: number): string {
  return variant && variant > 0 ? `Exam ${variant}` : "Mixed";
}

export function ExamSimulatorPanel({ onLaunchScenario }: ExamSimulatorPanelProps) {
  const [tracks, setTracks] = useState<TrackExamInfo[]>([]);
  const [attempts, setAttempts] = useState<ExamAttemptSummary[]>([]);
  const [track, setTrack] = useState("SAA-C03");
  const [variant, setVariant] = useState<number>(1);
  const [mode, setMode] = useState<"timed" | "practice">("timed");
  const [questionCount, setQuestionCount] = useState("12");
  const [timeLimit, setTimeLimit] = useState("15");

  const [activeExam, setActiveExam] = useState<ExamDetailResponse | null>(null);
  const [curIdx, setCurIdx] = useState(0);
  const [answers, setAnswers] = useState<Record<string, number>>({});
  const [flagged, setFlagged] = useState<Record<string, boolean>>({});
  const [remainingSec, setRemainingSec] = useState(0);
  const [busy, setBusy] = useState(false);
  const [errMsg, setErrMsg] = useState<string | null>(null);
  const answersRef = useRef<Record<string, number>>({});
  const busyRef = useRef(false);
  const activeExamRef = useRef<ExamDetailResponse | null>(null);

  useEffect(() => {
    answersRef.current = answers;
  }, [answers]);
  useEffect(() => {
    busyRef.current = busy;
  }, [busy]);
  useEffect(() => {
    activeExamRef.current = activeExam;
  }, [activeExam]);

  const loadMeta = async () => {
    try {
      const data = await fetchExamTracks();
      setTracks(data.tracks);
      setAttempts(data.attempts);
    } catch (e) {
      setErrMsg(`Failed to load exam tracks: ${String(e)}`);
    }
  };

  useEffect(() => {
    void loadMeta();
  }, []);

  useEffect(() => {
    if (!activeExam || activeExam.attempt.status !== "in_progress" || activeExam.attempt.mode !== "timed") {
      return;
    }
    const iv = window.setInterval(() => {
      setRemainingSec((prev) => (prev <= 1 ? 0 : prev - 1));
    }, 1000);
    return () => window.clearInterval(iv);
  }, [activeExam?.attempt.id, activeExam?.attempt.status, activeExam?.attempt.mode]);

  const submitCurrent = async () => {
    const cur = activeExamRef.current;
    if (!cur || cur.attempt.status !== "in_progress" || busyRef.current) return;
    setBusy(true);
    busyRef.current = true;
    setErrMsg(null);
    try {
      const graded = await submitExam(cur.attempt.id, answersRef.current);
      setActiveExam(graded);
      setAnswers({});
      setFlagged({});
      await loadMeta();
    } catch (e) {
      setErrMsg(`Failed to submit exam: ${String(e)}`);
    } finally {
      setBusy(false);
      busyRef.current = false;
    }
  };

  useEffect(() => {
    if (
      activeExam &&
      activeExam.attempt.status === "in_progress" &&
      activeExam.attempt.mode === "timed" &&
      remainingSec === 0
    ) {
      void submitCurrent();
    }
  }, [remainingSec, activeExam?.attempt.id, activeExam?.attempt.status, activeExam?.attempt.mode]);

  const computeRemaining = (att: ExamAttemptSummary) => {
    const deadlineMs = Date.parse(att.started_at) + att.time_limit_minutes * 60_000;
    if (Number.isNaN(deadlineMs)) return att.time_limit_minutes * 60;
    return Math.max(0, Math.floor((deadlineMs - Date.now()) / 1000));
  };

  const handleStart = async () => {
    setBusy(true);
    busyRef.current = true;
    setErrMsg(null);
    try {
      const resp = await startExam({
        track,
        variant: track === "All" ? 0 : variant,
        mode,
        question_count: Number(questionCount) || 12,
        time_limit_minutes: Number(timeLimit) || 15,
      });
      setActiveExam(resp);
      setCurIdx(0);
      setAnswers({});
      answersRef.current = {};
      setFlagged({});
      setRemainingSec(resp.attempt.time_limit_minutes * 60);
    } catch (e) {
      setErrMsg(`Failed to start exam: ${String(e)}`);
    } finally {
      setBusy(false);
      busyRef.current = false;
    }
  };

  const handleSubmit = async () => {
    await submitCurrent();
  };

  const handleReviewAttempt = async (id: string) => {
    setBusy(true);
    busyRef.current = true;
    setErrMsg(null);
    setAnswers({});
    answersRef.current = {};
    setFlagged({});
    try {
      const detail = await getExam(id);
      setActiveExam(detail);
      setCurIdx(0);
      if (detail.attempt.status === "in_progress") {
        setRemainingSec(computeRemaining(detail.attempt));
      }
    } catch (e) {
      setErrMsg(`Failed to load attempt: ${String(e)}`);
    } finally {
      setBusy(false);
      busyRef.current = false;
    }
  };

  if (activeExam && activeExam.attempt.status === "in_progress" && activeExam.questions) {
    const qs = activeExam.questions;
    const q = qs[curIdx];
    const answeredCount = Object.keys(answers).length;
    return (
      <SpaceBetween size="m">
        {errMsg && <Alert type="error" dismissible onDismiss={() => setErrMsg(null)}>{errMsg}</Alert>}
        <Container
          header={
            <Header
              variant="h2"
              description={`${activeExam.attempt.track} · ${formatVariantLabel(activeExam.attempt.variant)} · ${activeExam.attempt.mode === "timed" ? "Timed Exam" : "Practice Mode"} · Answered ${answeredCount}/${qs.length}`}
              actions={
                <SpaceBetween direction="horizontal" size="s">
                  {activeExam.attempt.mode === "timed" && (
                    <Badge color={remainingSec < 120 ? "red" : "blue"}>Time Left: {formatMMSS(remainingSec)}</Badge>
                  )}
                  <Button variant="primary" loading={busy} onClick={handleSubmit}>
                    Submit Exam
                  </Button>
                </SpaceBetween>
              }
            >
              Question {curIdx + 1} of {qs.length}
            </Header>
          }
        >
          <SpaceBetween size="m">
            <ProgressBar value={Math.round((answeredCount / Math.max(1, qs.length)) * 100)} label="Completion" />
            <SpaceBetween direction="horizontal" size="xxs">
              {qs.map((item, i) => {
                const isAns = item.id in answers;
                const isFlag = Boolean(flagged[item.id]);
                return (
                  <Button
                    key={item.id}
                    variant={i === curIdx ? "primary" : isAns ? "normal" : "link"}
                    onClick={() => setCurIdx(i)}
                  >
                    {i + 1}{isFlag ? "*" : ""}
                  </Button>
                );
              })}
            </SpaceBetween>
            <SpaceBetween direction="horizontal" size="xs">
              <Badge color="blue">{q.track}</Badge>
              <Badge color="grey">{q.domain}</Badge>
              {flagged[q.id] && <Badge color="red">Flagged</Badge>}
            </SpaceBetween>
            <Box fontSize="heading-s">{q.stem}</Box>
            <RadioGroup
              value={q.id in answers ? String(answers[q.id]) : null}
              onChange={({ detail }) => setAnswers((prev) => ({ ...prev, [q.id]: Number(detail.value) }))}
              items={q.options.map((opt, idx) => ({
                value: String(idx),
                label: `${String.fromCharCode(65 + idx)}. ${opt}`,
              }))}
            />
            <SpaceBetween direction="horizontal" size="s">
              <Button disabled={curIdx === 0} onClick={() => setCurIdx((i) => Math.max(0, i - 1))}>
                Previous
              </Button>
              <Button onClick={() => setFlagged((prev) => ({ ...prev, [q.id]: !prev[q.id] }))}>
                {flagged[q.id] ? "Unflag" : "Flag for Review"}
              </Button>
              <Button disabled={curIdx >= qs.length - 1} onClick={() => setCurIdx((i) => Math.min(qs.length - 1, i + 1))}>
                Next
              </Button>
            </SpaceBetween>
          </SpaceBetween>
        </Container>
      </SpaceBetween>
    );
  }

  if (activeExam && activeExam.attempt.status === "submitted" && activeExam.graded_questions) {
    const att = activeExam.attempt;
    const doms = Object.values(activeExam.domain_scores ?? {}).sort((a, b) => a.domain.localeCompare(b.domain));
    return (
      <SpaceBetween size="m">
        {errMsg && <Alert type="error" dismissible onDismiss={() => setErrMsg(null)}>{errMsg}</Alert>}
        <Alert
          type={att.passed ? "success" : "warning"}
          header={att.passed ? `PASSED — ${att.score_percent}% (${att.correct_count}/${att.total_count})` : `NEEDS REVIEW — ${att.score_percent}% (${att.correct_count}/${att.total_count})`}
        >
          Track: {att.track} ({formatVariantLabel(att.variant)}) · Required passing threshold: {att.passing_percent}% · Review explanations and jump into hands-on labs for missed domains below.
        </Alert>

        <Container
          header={
            <Header
              variant="h2"
              actions={<Button onClick={() => { setActiveExam(null); setAnswers({}); setFlagged({}); setErrMsg(null); }}>Back to Exam Setup</Button>}
            >
              Domain Score Breakdown
            </Header>
          }
        >
          <SpaceBetween size="s">
            {doms.map((ds) => (
              <div key={ds.domain}>
                <SpaceBetween direction="horizontal" size="xs">
                  <StatusIndicator type={ds.percent >= att.passing_percent ? "success" : "error"}>
                    {ds.domain}
                  </StatusIndicator>
                  <Badge color={ds.percent >= att.passing_percent ? "green" : "red"}>
                    {ds.correct}/{ds.total} ({ds.percent}%)
                  </Badge>
                </SpaceBetween>
                <ProgressBar
                  value={ds.percent}
                  description={`${ds.correct}/${ds.total} correct (target ${att.passing_percent}%)`}
                />
              </div>
            ))}
          </SpaceBetween>
        </Container>

        <SpaceBetween size="s">
          {activeExam.graded_questions.map((gq, i) => (
            <Container
              key={gq.id}
              header={
                <Header
                  variant="h3"
                  actions={
                    gq.related_scenario_id ? (
                      <Button onClick={() => onLaunchScenario(gq.related_scenario_id!)}>
                        Practice Lab
                      </Button>
                    ) : undefined
                  }
                >
                  <SpaceBetween direction="horizontal" size="xs">
                    <StatusIndicator type={gq.is_correct ? "success" : "error"}>
                      Q{i + 1} — {gq.is_correct ? "Correct" : "Incorrect"}
                    </StatusIndicator>
                    <Badge color="grey">{gq.domain}</Badge>
                  </SpaceBetween>
                </Header>
              }
            >
              <SpaceBetween size="xs">
                <Box fontWeight="bold">{gq.stem}</Box>
                <Box>
                  Your answer:{" "}
                  <strong>
                    {gq.user_answer == null
                      ? "Unanswered"
                      : `${String.fromCharCode(65 + gq.user_answer)}. ${gq.options[gq.user_answer]}`}
                  </strong>
                </Box>
                <Box color="text-status-success">
                  Correct answer: <strong>{String.fromCharCode(65 + gq.correct_index)}. {gq.options[gq.correct_index]}</strong>
                </Box>
                <Alert type="info" header="Explanation">{gq.explanation}</Alert>
              </SpaceBetween>
            </Container>
          ))}
        </SpaceBetween>
      </SpaceBetween>
    );
  }

  const selectedTrackInfo = tracks.find((t) => t.code === track);
  const variantOptions =
    track === "All"
      ? [{ label: "All Variants (Mixed)", value: "0" }]
      : [
          ...(selectedTrackInfo?.variants && selectedTrackInfo.variants.length > 0
            ? selectedTrackInfo.variants.map((v) => ({
                label: `${v.name} (${v.question_count} Qs)`,
                value: String(v.variant),
              }))
            : [1, 2, 3, 4].map((v) => ({ label: `Exam ${v} (12 Qs)`, value: String(v) }))),
          { label: "All Variants (Mixed)", value: "0" },
        ];
  const activeVariantLabel =
    variantOptions.find((o) => o.value === String(track === "All" ? 0 : variant))?.label ??
    formatVariantLabel(track === "All" ? 0 : variant);
  const countChoices = track === "All" || variant === 0 ? ["6", "12", "24", "48"] : ["6", "12"];

  return (
    <SpaceBetween size="m">
      {errMsg && <Alert type="error" dismissible onDismiss={() => setErrMsg(null)}>{errMsg}</Alert>}
      <Container
        header={
          <Header
            variant="h2"
            description="Server-graded certification practice exams — 4 distinct variants per certification, answers withheld until submission"
            actions={
              <Button variant="primary" loading={busy} onClick={handleStart}>
                Start Exam
              </Button>
            }
          >
            Timed Exam Simulator
          </Header>
        }
      >
        <ColumnLayout columns={5}>
          <FormField label="Certification Track">
            <Select
              selectedOption={{ label: track, value: track }}
              onChange={({ detail }) => {
                const next = detail.selectedOption.value || "SAA-C03";
                setTrack(next);
                if (next === "All") {
                  setVariant(0);
                } else {
                  setVariant(1);
                  setQuestionCount("12");
                }
              }}
              options={[
                { label: "All Tracks (Mixed)", value: "All" },
                ...tracks.map((t) => ({ label: `${t.code} (${t.question_count} Qs)`, value: t.code })),
              ]}
            />
          </FormField>
          <FormField label="Exam Variant">
            <Select
              disabled={track === "All"}
              selectedOption={{ label: activeVariantLabel, value: String(track === "All" ? 0 : variant) }}
              onChange={({ detail }) => {
                const nextV = Number(detail.selectedOption.value ?? 1);
                setVariant(nextV);
                if (nextV > 0 && Number(questionCount) > 12) {
                  setQuestionCount("12");
                }
              }}
              options={variantOptions}
            />
          </FormField>
          <FormField label="Mode">
            <Select
              selectedOption={{ label: mode === "timed" ? "Timed Exam" : "Practice Mode", value: mode }}
              onChange={({ detail }) => setMode((detail.selectedOption.value as "timed" | "practice") || "timed")}
              options={[
                { label: "Timed Exam", value: "timed" },
                { label: "Practice Mode", value: "practice" },
              ]}
            />
          </FormField>
          <FormField label="Questions">
            <Select
              selectedOption={{ label: questionCount, value: questionCount }}
              onChange={({ detail }) => setQuestionCount(detail.selectedOption.value || "12")}
              options={countChoices.map((v) => ({ label: v, value: v }))}
            />
          </FormField>
          <FormField label="Time Limit (minutes)">
            <Select
              selectedOption={{ label: `${timeLimit} min`, value: timeLimit }}
              onChange={({ detail }) => setTimeLimit(detail.selectedOption.value || "15")}
              options={["10", "15", "30", "60"].map((v) => ({ label: `${v} min`, value: v }))}
            />
          </FormField>
        </ColumnLayout>
      </Container>

      <Table
        header={<Header variant="h2" counter={`(${attempts.length})`}>Past Attempts</Header>}
        empty="No exam attempts yet. Start your first mock exam above."
        columnDefinitions={[
          { id: "track", header: "Track", cell: (a) => a.track },
          { id: "variant", header: "Variant", cell: (a) => formatVariantLabel(a.variant) },
          { id: "mode", header: "Mode", cell: (a) => a.mode },
          { id: "status", header: "Status", cell: (a) => (
            <StatusIndicator type={a.status === "submitted" ? (a.passed ? "success" : "warning") : "in-progress"}>
              {a.status === "submitted" ? (a.passed ? "Passed" : "Needs Review") : "In Progress"}
            </StatusIndicator>
          ) },
          { id: "score", header: "Score", cell: (a) => (a.status === "submitted" ? `${a.score_percent}% (${a.correct_count}/${a.total_count})` : "—") },
          { id: "started", header: "Started", cell: (a) => new Date(a.started_at).toLocaleString() },
          { id: "action", header: "Action", cell: (a) => (
            <Button onClick={() => handleReviewAttempt(a.id)}>
              {a.status === "submitted" ? "Review" : "Resume"}
            </Button>
          ) },
        ]}
        items={attempts}
      />
    </SpaceBetween>
  );
}
