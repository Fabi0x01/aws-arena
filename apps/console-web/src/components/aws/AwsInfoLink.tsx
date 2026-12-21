import Link from "@cloudscape-design/components/link";
import { useOptionalConsole } from "../../context/ConsoleContext";

export interface AwsInfoLinkProps {
  service?: string;
  view?: string;
  ariaLabel?: string;
}

export function AwsInfoLink({ service, view, ariaLabel }: AwsInfoLinkProps) {
  const consoleCtx = useOptionalConsole();
  return (
    <Link
      variant="info"
      ariaLabel={ariaLabel}
      onFollow={() => consoleCtx?.openHelp(service, view)}
    >
      Info
    </Link>
  );
}
