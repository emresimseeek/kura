import { useEffect, useState } from "react";
import { useStopAgent } from "@/api/agents";
import { type AgentAction, useAgentAction } from "@/api/issues";
import type { AgentState } from "@/api/types";
import { Button } from "@/components/ui/button";
import { t } from "@/i18n";

/** Whether an agent that should work on its issue does not. Nobody stopped it. */
export const isIdle = (state: AgentState | null) => state === "not_started" || state === "quiet";

/** How long the buttons that follow an action take no click, in milliseconds. */
export const restAfterAction = 1_000;

/**
 * After an action other buttons stand where the pressed one was, and "Take back" where "Stop" was.
 * The second click of a double click is not meant for them. Starts again when the state arrives.
 */
function useRest(state: AgentState | null): [resting: boolean, rest: () => void] {
  const [resting, setResting] = useState(false);
  // biome-ignore lint/correctness/useExhaustiveDependencies: another state brings other buttons
  useEffect(() => {
    if (!resting) return;
    const timer = setTimeout(() => setResting(false), restAfterAction);
    return () => clearTimeout(timer);
  }, [resting, state]);
  return [resting, () => setResting(true)];
}

/** What a person can do about the agent of an issue. Shows nothing in the other states. */
export function AgentActions({
  issueId,
  state,
  paused = false,
  onSend,
}: {
  issueId: string;
  state: AgentState | null;
  /** The owner has stopped all work of the agent, so nobody can start it here. */
  paused?: boolean;
  /** Runs before an action is sent. */
  onSend?: () => void;
}) {
  const act = useAgentAction();
  const stop = useStopAgent();
  const [resting, rest] = useRest(state);
  const busy = act.isPending || stop.isPending || resting;
  const button = (action: AgentAction, label: string, title?: string) => (
    <Button
      variant="outline"
      size="sm"
      title={title}
      disabled={busy}
      pending={act.isPending && act.variables.action === action}
      onClick={() => {
        onSend?.();
        act.mutate({ id: issueId, action }, { onSuccess: rest });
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
      onClick={() => stop.mutate(issueId, { onSuccess: rest })}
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
      {!paused && button("resend", t("issues.agent.again"))}
      {button("take-back", t("issues.agent.takeBack"), t("issues.agent.takeBackHint"))}
    </>
  );
}
