import { useQueryClient } from "@tanstack/react-query";
import { useEffect, useRef, useState } from "react";
import { toast } from "sonner";
import { type Completion, isUnmet, type Refused, serveCompletions } from "@/api/completion";
import { DialogPart } from "@/components/part-boundary";
import { errorMessage } from "@/lib/errors";
import { lazyPart } from "@/lib/lazy-part";

const CompleteDialog = lazyPart(() => import("./complete-dialog"));

interface Waiting extends Completion {
  id: number;
}

const send = (refused: Refused) => (refused.kind === "issue" ? refused.send({}) : refused.send({}));

const isSame = (a: Refused, b: Refused) => a.kind === b.kind && a.id === b.id;

/**
 * Asks for what a standard misses after a refused change. The shell renders it once per workspace.
 * Several issues can wait, for example after a bulk change, and are asked for one after the other.
 */
export function CompletionHost() {
  const queryClient = useQueryClient();
  const [waiting, setWaiting] = useState<Waiting[]>([]);
  const [finished, setFinished] = useState(0);
  /** The next one of a series often has the same reason. */
  const [reason, setReason] = useState("");
  const count = useRef(0);
  const open = useRef(waiting);

  useEffect(() => {
    open.current = waiting;
  }, [waiting]);
  useEffect(() => {
    const stop = serveCompletions((completion) => {
      count.current += 1;
      const id = count.current;
      setWaiting((now) => [...now, { ...completion, id }]);
    });
    return () => {
      stop();
      // Whoever waits for an answer gets one when the workspace is left.
      for (const item of open.current) item.onCancel?.();
    };
  }, []);

  const [current] = waiting;
  if (!current) return null;

  const drop = (gone: Waiting[]) => {
    const ids = new Set(gone.map((item) => item.id));
    setWaiting((now) => now.filter((item) => !ids.has(item.id)));
    const all = gone.length === waiting.length;
    setFinished(all ? 0 : finished + 1);
    if (all) setReason("");
  };
  const cancel = (gone: Waiting[]) => {
    drop(gone);
    for (const item of gone) item.onCancel?.();
  };

  const onDone = async () => {
    // Another change of the same issue may need nothing more now.
    const settled = [current];
    for (const item of waiting.slice(1)) {
      if (!isSame(item.refused, current.refused)) continue;
      try {
        await send(item.refused);
      } catch (error) {
        if (isUnmet(error)) continue;
        toast.error(errorMessage(error));
        item.onCancel?.();
      }
      settled.push(item);
    }
    drop(settled);
    for (const queryKey of [["issues"], ["issue"], ["pages"], ["page"], ["workspace"]]) {
      void queryClient.invalidateQueries({ queryKey });
    }
  };

  return (
    <DialogPart onClose={() => cancel(waiting)}>
      <CompleteDialog
        completion={current}
        step={finished + 1}
        count={finished + waiting.length}
        reason={reason}
        onReason={setReason}
        onDone={onDone}
        onSkip={() => cancel([current])}
        onCancel={() => cancel(waiting)}
      />
    </DialogPart>
  );
}
