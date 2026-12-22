import { useStopAgent } from "@/api/agents";
import { type AgentAction, useAgentAction } from "@/api/issues";
import type { AgentState } from "@/api/types";
import { Button } from "@/components/ui/button";
import { t } from "@/i18n";

/** Whether an agent that should work on its issue does not. Nobody stopped it. */
export const isIdle = (state: AgentState | null) => state === "not_started" || state === "quiet";

/** What a person can do about the agent of an issue. Shows nothing in the other states. */
export function AgentActions({
  issueId,
  state,
  onSend,
}: {
  issueId: string;
  state: AgentState | null;
  /** Runs before an action is sent. */
  onSend?: () => void;
}) {
  const act = useAgentAction();
  const stop = useStopAgent();
  const busy = act.isPending || stop.isPending;
  const button = (action: AgentAction, label: string, title?: string) => (
    <Button
      variant="outline"
      size="sm"
      title={title}
      disabled={busy}
      pending={act.isPending && act.variables.action === action}
      onClick={() => {
        onSend?.();
        act.mutate({ id: issueId, action });
      }}
    >
      {label}
    </Button>
  );
  // Without a question, because it can be started again.
  const stopButton = (
    <Button
      variant="outline"
      size="sm"
      disabled={busy}
      pending={stop.isPending}
      onClick={() => stop.mutate(issueId)}
    >
      {t("issues.agent.stop")}
    </Button>
  );
  if (state === "needs_approval") return button("approve", t("issues.agent.approve"));
  if (state === "working") return stopButton;
  if (state === "queued") {
    return (
      <>
        {button("resend", t("issues.agent.resend"))}
        {stopButton}
      </>
    );
  }
  if (!isIdle(state) && state !== "stopped") return null;
  return (
    <>
      {button("resend", t("issues.agent.again"))}
      {button("take-back", t("issues.agent.takeBack"), t("issues.agent.takeBackHint"))}
    </>
  );
}
