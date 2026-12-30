import type { Automation } from "@/api/types";
import { Button } from "@/components/ui/button";
import { DialogBody, DialogFooter } from "@/components/ui/dialog";
import { t } from "@/i18n";
import { Modal } from "../components/form";
import { RunsList } from "./runs-list";

export function RunsDialog({
  automation,
  onClose,
}: {
  automation: Automation;
  onClose: () => void;
}) {
  return (
    <Modal
      open
      onOpenChange={(open) => !open && onClose()}
      title={t("settings.automations.runsTitle", { name: automation.name })}
      className="sm:max-w-2xl"
    >
      <DialogBody>
        <RunsList automation={automation} onOpenIssue={onClose} showAutomationLink />
      </DialogBody>
      <DialogFooter>
        <Button variant="outline" onClick={onClose}>
          {t("common.close")}
        </Button>
      </DialogFooter>
    </Modal>
  );
}
