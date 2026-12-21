import { toast } from "sonner";
import type { BulkResult } from "@/api/types";
import { t } from "@/i18n";
import { codeMessage } from "@/lib/errors";

/** Says how many issues a change left out, and why the first of them. */
export function reportFailed({ failed }: BulkResult) {
  const [example] = failed;
  if (!example) return;
  const detail = codeMessage(example.code, example.detail);
  toast.error(t("issues.bulk.failed", { count: failed.length, detail }));
}
