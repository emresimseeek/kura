import { TriangleAlert } from "lucide-react";
import { useState } from "react";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import type { TextDraft } from "@/hooks/use-draft";
import { t } from "@/i18n";
import { copyText } from "@/lib/clipboard";

interface TextConflictProps {
  draft: Pick<TextDraft, "conflict" | "mine" | "keepMine" | "discard">;
  className?: string;
}

/** Asks what to do with unsaved text after someone else saved. Renders nothing without a conflict. */
export function TextConflict({ draft, className }: TextConflictProps) {
  const [copied, setCopied] = useState<boolean>();
  if (!draft.conflict) return null;
  return (
    <Alert className={className}>
      <TriangleAlert aria-hidden="true" />
      <AlertTitle>{t("common.conflict.title")}</AlertTitle>
      <AlertDescription>{t("common.conflict.description")}</AlertDescription>
      <div className="col-start-2 mt-2 flex flex-wrap items-center gap-2">
        <Button variant="outline" size="sm" onClick={() => void draft.keepMine()}>
          {t("common.conflict.keepMine")}
        </Button>
        <Button variant="outline" size="sm" onClick={draft.discard}>
          {t("common.conflict.takeTheirs")}
        </Button>
        <Button
          variant="outline"
          size="sm"
          onClick={() => void copyText(draft.mine).then(setCopied)}
        >
          {t("common.conflict.copyMine")}
        </Button>
        <span role="status" className="text-muted-foreground text-xs">
          {copied !== undefined && t(copied ? "common.copied" : "common.copyFailed")}
        </span>
      </div>
    </Alert>
  );
}
