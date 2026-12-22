import { Link } from "@tanstack/react-router";
import { apiUrl } from "@/api/client";
import { Markdown } from "@/components/editor";
import {
  Dialog,
  DialogBody,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { focusContent } from "@/components/ui/return-focus";
import { useProject } from "@/features/shell";
import { t } from "@/i18n";
import { releaseWorkflow } from "./release-data";

/** The workflow for GitHub Actions, ready to copy, and what has to be done around it. */
export function ReleaseCiDialog({ onClose }: { onClose: () => void }) {
  const project = useProject();
  const address = new URL(apiUrl(`/projects/${project.id}/releases/publish`), window.location.href);
  const workflow = releaseWorkflow(address.href, project.key);
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent className="sm:max-w-3xl" onOpenAutoFocus={focusContent}>
        <DialogHeader>
          <DialogTitle>{t("planning.release.ciTitle", { project: project.key })}</DialogTitle>
          <DialogDescription>{t("planning.release.ciDescription")}</DialogDescription>
        </DialogHeader>
        <DialogBody>
          <ol className="grid list-decimal grid-cols-1 gap-3 pl-5 marker:text-muted-foreground">
            <li>
              {t("planning.release.ciKey")}{" "}
              <Link to="/settings/api-keys" className="underline underline-offset-3">
                {t("planning.release.ciKeyLink")}
              </Link>
            </li>
            <li>{t("planning.release.ciSecret", { secret: "KURA_KEY" })}</li>
            <li className="min-w-0">
              {t("planning.release.ciFile", { file: ".github/workflows/kura-release.yml" })}
              <div className="mt-2">
                <Markdown value={`\`\`\`yaml\n${workflow}\`\`\``} />
              </div>
              <p className="mt-2 text-muted-foreground">{t("planning.release.ciStep")}</p>
            </li>
            <li>{t("planning.release.ciPush")}</li>
          </ol>
        </DialogBody>
      </DialogContent>
    </Dialog>
  );
}
