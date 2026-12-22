import { useState } from "react";
import { isApiError } from "@/api/client";
import type { StandardMissing } from "@/api/types";
import { TextField } from "@/components/text-field";
import { t } from "@/i18n";
import { doneGapText } from "@/lib/standard-fields";

/** The longest reason that the server takes. */
const reasonLength = 500;

/** What an issue lacks before it can be done, one sentence each. */
export function DoneGaps({ gaps }: { gaps: StandardMissing[] }) {
  if (gaps.length === 0) return null;
  return (
    <ul className="grid gap-1">
      {gaps.map((gap) => (
        <li key={gap.name}>{doneGapText(gap)}</li>
      ))}
    </ul>
  );
}

/** Takes the reason of a person who goes on without what is missing. */
export function ReasonField(props: {
  value: string;
  onChange: (value: string) => void;
  /** Why it cannot go on like this. */
  problem?: string;
  autoFocus?: boolean;
}) {
  return (
    <TextField
      label={t("standards.done.reason")}
      description={t("standards.done.reasonHint")}
      error={props.problem}
      autoComplete="off"
      autoFocus={props.autoFocus}
      maxLength={reasonLength}
      value={props.value}
      onChange={(event) => props.onChange(event.target.value)}
    />
  );
}

/** For forms that ask themselves when an issue cannot be done yet. */
export function useBeforeDone() {
  const [gaps, setGaps] = useState<StandardMissing[]>([]);
  const [again, setAgain] = useState(false);
  const [reason, setReason] = useState("");
  const asks = gaps.length > 0;
  return {
    /** What to send along. Only what the person sees in the form counts. */
    reason: (asks && reason.trim()) || undefined,
    onError: (error: unknown) => {
      if (!isApiError(error, "done_unmet")) return;
      setAgain(asks);
      setGaps(error.missing);
    },
    /** Something else was chosen, or it is through. */
    clear: () => {
      setGaps([]);
      setAgain(false);
      setReason("");
    },
    field: asks && (
      <div className="grid gap-3">
        <div className="grid gap-1.5">
          <p className="font-medium">{t("standards.done.missing")}</p>
          <DoneGaps gaps={gaps} />
        </div>
        <ReasonField
          autoFocus
          value={reason}
          onChange={setReason}
          problem={again && !reason.trim() ? t("standards.done.reasonEmpty") : undefined}
        />
      </div>
    ),
  };
}
