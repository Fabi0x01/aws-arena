import { useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import Box from "@cloudscape-design/components/box";
import Button from "@cloudscape-design/components/button";
import Container from "@cloudscape-design/components/container";
import FormField from "@cloudscape-design/components/form-field";
import Header from "@cloudscape-design/components/header";
import Input from "@cloudscape-design/components/input";
import Modal from "@cloudscape-design/components/modal";
import Select from "@cloudscape-design/components/select";
import SpaceBetween from "@cloudscape-design/components/space-between";
import Table from "@cloudscape-design/components/table";
import Textarea from "@cloudscape-design/components/textarea";
import {
  colorBackgroundCellShaded,
  colorBorderDividerDefault,
  colorTextBodyDefault,
} from "@cloudscape-design/design-tokens";
import { awsQuery, extractXmlFirst, prettyJson } from "../awsClient";
import { useFlash } from "../context/ConsoleContext";
import { ServiceIcon } from "../icons/ServiceIcons";

export interface OIDCPrincipal {
  arn: string;
  name: string;
  oidc?: { url: string; client_id_list?: string[]; thumbprint_list?: string[]; created_at?: string };
}

export function OIDCProvidersView({ providers }: { providers: OIDCPrincipal[] }) {
  const { notifySuccess, notifyError } = useFlash();
  const qc = useQueryClient();
  const [open, setOpen] = useState(false);
  const [urlVal, setUrlVal] = useState("https://token.actions.githubusercontent.com");
  const [audVal, setAudVal] = useState("sts.amazonaws.com");
  const [tpVal, setTpVal] = useState("6938fd4d98bab03faadb97b34396831e3780aea1");
  const [busy, setBusy] = useState(false);

  const create = async () => {
    setBusy(true);
    try {
      await awsQuery("iam", "CreateOpenIDConnectProvider", {
        Url: urlVal.trim(),
        "ClientIDList.member.1": audVal.trim(),
        "ThumbprintList.member.1": tpVal.trim(),
      });
      notifySuccess("Created OIDC provider");
      qc.invalidateQueries({ queryKey: ["iam"] });
      setOpen(false);
    } catch (e) {
      notifyError("Failed to create OIDC provider", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const remove = async (arn: string) => {
    setBusy(true);
    try {
      await awsQuery("iam", "DeleteOpenIDConnectProvider", { OpenIDConnectProviderArn: arn });
      notifySuccess("Deleted OIDC provider");
      qc.invalidateQueries({ queryKey: ["iam"] });
    } catch (e) {
      notifyError("Failed to delete OIDC provider", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <SpaceBetween size="l">
      <Table
        wrapLines
        header={
          <Header
            variant="h1"
            counter={`(${providers.length})`}
            actions={<Button variant="primary" onClick={() => setOpen(true)}>Add provider</Button>}
          >
            <span className="aws-page-title-wrap"><ServiceIcon id="iam" size="md" /><span>Identity providers (OIDC)</span></span>
          </Header>
        }
        items={providers}
        columnDefinitions={[
          { id: "arn", header: "Provider ARN", cell: (p) => <span className="aws-mono" style={{ wordBreak: "break-all" }}>{p.arn}</span> },
          { id: "url", header: "URL", cell: (p) => <span style={{ wordBreak: "break-all" }}>{p.oidc?.url || p.name}</span> },
          { id: "aud", header: "Audiences", cell: (p) => (p.oidc?.client_id_list ?? []).join(", ") || "—" },
          { id: "act", header: "Action", width: 90, cell: (p) => <Button variant="inline-link" disabled={busy} onClick={() => remove(p.arn)}>Delete</Button> },
        ]}
        empty={<Box textAlign="center">No OIDC identity providers registered yet.</Box>}
      />

      <Modal
        visible={open}
        onDismiss={() => setOpen(false)}
        header="Add OpenID Connect provider"
        footer={<Box float="right"><SpaceBetween direction="horizontal" size="xs"><Button onClick={() => setOpen(false)}>Cancel</Button><Button variant="primary" loading={busy} onClick={create}>Add provider</Button></SpaceBetween></Box>}
      >
        <SpaceBetween size="m">
          <FormField label="Provider URL"><Input value={urlVal} onChange={({ detail }) => setUrlVal(detail.value)} /></FormField>
          <FormField label="Audience (Client ID)"><Input value={audVal} onChange={({ detail }) => setAudVal(detail.value)} /></FormField>
          <FormField label="Thumbprint"><Input value={tpVal} onChange={({ detail }) => setTpVal(detail.value)} /></FormField>
        </SpaceBetween>
      </Modal>
    </SpaceBetween>
  );
}

export function STSDecoderView() {
  const { notifySuccess, notifyError } = useFlash();
  const [encoded, setEncoded] = useState("");
  const [decoded, setDecoded] = useState("");
  const [roleArn, setRoleArn] = useState("");
  const [jwt, setJwt] = useState("");
  const [wiResult, setWiResult] = useState("");
  const [busy, setBusy] = useState(false);

  const decode = async () => {
    setBusy(true);
    try {
      const xml = await awsQuery("sts", "DecodeAuthorizationMessage", { EncodedMessage: encoded.trim() });
      setDecoded(prettyJson(extractXmlFirst(xml, "DecodedMessage")));
      notifySuccess("Decoded authorization message");
    } catch (e) {
      notifyError("Decode failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const assumeWI = async () => {
    setBusy(true);
    try {
      const xml = await awsQuery("sts", "AssumeRoleWithWebIdentity", {
        RoleArn: roleArn.trim(),
        RoleSessionName: "console-wi-test",
        WebIdentityToken: jwt.trim(),
      });
      setWiResult(`Assumed: ${extractXmlFirst(xml, "Arn")}\nAccessKeyId: ${extractXmlFirst(xml, "AccessKeyId")}`);
      notifySuccess("Web identity role assumed");
    } catch (e) {
      notifyError("AssumeRoleWithWebIdentity failed", e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <SpaceBetween size="l">
      <Header variant="h1">
        <span className="aws-page-title-wrap"><ServiceIcon id="iam" size="md" /><span>STS Decoder &amp; Federation Tester</span></span>
      </Header>

      <Container header={<Header variant="h2">DecodeAuthorizationMessage</Header>}>
        <SpaceBetween size="s">
          <FormField label="Encoded authorization failure message (Base64)">
            <Textarea rows={4} className="aws-code-editor" value={encoded} onChange={({ detail }) => setEncoded(detail.value)} placeholder="Paste the encoded message from an AccessDenied error..." />
          </FormField>
          <Button variant="primary" loading={busy} disabled={!encoded.trim()} onClick={decode}>Decode message</Button>
          {decoded && (
            <pre
              className="aws-mono"
              style={{
                margin: 0,
                padding: 10,
                background: colorBackgroundCellShaded,
                color: colorTextBodyDefault,
                border: `1px solid ${colorBorderDividerDefault}`,
                borderRadius: 6,
                fontSize: 12,
              }}
            >
              {decoded}
            </pre>
          )}
        </SpaceBetween>
      </Container>

      <Container header={<Header variant="h2">AssumeRoleWithWebIdentity tester</Header>}>
        <SpaceBetween size="s">
          <FormField label="Role ARN"><Input value={roleArn} onChange={({ detail }) => setRoleArn(detail.value)} placeholder="arn:aws:iam::111111111111:role/GHDeploy" /></FormField>
          <FormField label="Web Identity JWT"><Textarea rows={3} className="aws-code-editor" value={jwt} onChange={({ detail }) => setJwt(detail.value)} /></FormField>
          <Button loading={busy} disabled={!roleArn.trim() || !jwt.trim()} onClick={assumeWI}>Test AssumeRoleWithWebIdentity</Button>
          {wiResult && (
            <pre
              className="aws-mono"
              style={{
                margin: 0,
                padding: 10,
                background: colorBackgroundCellShaded,
                color: colorTextBodyDefault,
                border: `1px solid ${colorBorderDividerDefault}`,
                borderRadius: 6,
                fontSize: 12,
              }}
            >
              {wiResult}
            </pre>
          )}
        </SpaceBetween>
      </Container>
    </SpaceBetween>
  );
}

export function VisualPolicyBuilder({ onApply }: { onApply: (docJson: string) => void }) {
  const [effect, setEffect] = useState("Allow");
  const [service, setService] = useState("s3");
  const [actions, setActions] = useState("s3:GetObject, s3:ListBucket");
  const [resource, setResource] = useState("*");

  const apply = () => {
    const actList = actions.split(",").map((s) => s.trim()).filter(Boolean);
    onApply(prettyJson({
      Version: "2012-10-17",
      Statement: [{
        Effect: effect,
        Action: actList.length ? actList : [`${service}:*`],
        Resource: resource.trim() || "*",
      }],
    }));
  };

  return (
    <SpaceBetween size="xs">
      <SpaceBetween direction="horizontal" size="xs">
        <Select selectedOption={{ value: effect, label: effect }} onChange={({ detail }) => setEffect(detail.selectedOption.value || "Allow")} options={[{ value: "Allow", label: "Allow" }, { value: "Deny", label: "Deny" }]} />
        <Input value={service} onChange={({ detail }) => setService(detail.value)} placeholder="Service (e.g. s3)" />
        <Input value={actions} onChange={({ detail }) => setActions(detail.value)} placeholder="s3:GetObject, s3:ListBucket" />
        <Input value={resource} onChange={({ detail }) => setResource(detail.value)} placeholder="Resource ARN or *" />
        <Button onClick={apply}>Build JSON</Button>
      </SpaceBetween>
    </SpaceBetween>
  );
}
