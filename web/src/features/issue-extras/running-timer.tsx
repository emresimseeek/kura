import { Link } from "@tanstack/react-router";
import { Square, Timer as TimerIcon } from "lucide-react";
import { useEffect, useState } from "react";
import { useRunningTimer, useStopRunningTimer } from "@/api/issue-extras";
import { IconButton } from "@/components/icon-button";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";

/** The running timer for the top bar. Renders nothing while none runs. */
export function RunningTimer() {
  const timer = useRunningTimer().data;
  const stop = useStopRunningTimer();
  if (!timer) return null;

  return (
    <div
      data-slot="running-timer"
      className="flex h-8 shrink-0 items-center gap-1 rounded-lg border pr-0.5 pl-2"
    >
      <TimerIcon aria-hidden="true" className="size-3.5 text-muted-foreground max-sm:hidden" />
      <Link
        to="/i/$ref"
        params={{ ref: timer.issue_id }}
        title={timer.issue_title}
        className="flex items-center gap-1.5 rounded-sm tabular-nums outline-none @max-xl:text-xs hover:underline focus-visible:ring-2 focus-visible:ring-ring"
      >
        <span className="text-muted-foreground text-xs max-sm:sr-only">{timer.issue_key}</span>
        <Elapsed since={timer.started_at} />
      </Link>
      <IconButton
        size="icon-xs"
        label={t("extras.timer.stop", { key: timer.issue_key })}
        disabled={stop.isPending}
        onClick={() => stop.mutate(timer.id)}
      >
        <Square aria-hidden="true" />
      </IconButton>
    </div>
  );
}

/**
 * Such as "1:04:09", counted up once a second. Narrow, there are no seconds from a hundred hours
 * on, so that the title beside it has the least room at 99:59:59.
 */
function Elapsed({ since }: { since: number }) {
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    const interval = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(interval);
  }, []);

  const seconds = Math.max(0, Math.floor((now - since) / 1000));
  const hours = Math.floor(seconds / 3600);
  const pad = (value: number) => String(value).padStart(2, "0");
  return (
    <span role="timer" aria-label={t("extras.timer.elapsed")} className="font-medium">
      {hours}:{pad(Math.floor(seconds / 60) % 60)}
      <span className={cn(hours >= 100 && "@max-xl:hidden")}>:{pad(seconds % 60)}</span>
    </span>
  );
}
