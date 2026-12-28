import { PinOff } from "lucide-react";
import { usePinFilter, useUnpinFilter } from "@/api/issues";
import { IconButton } from "@/components/icon-button";
import { SortableList } from "@/components/sortable-list";
import {
  Dialog,
  DialogBody,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { t } from "@/i18n";
import { type Pin, PinIcon } from "./pinned";
import { useWorkspace } from "./scope";

/** Order and removal of the pinned filters. */
export default function PinnedDialog({ pins, onClose }: { pins: Pin[]; onClose: () => void }) {
  const { id } = useWorkspace();
  const pin = usePinFilter(id);
  const unpin = useUnpinFilter(id);
  const items = pins.map((item) => ({ ...item, id: item.filter.id, name: item.filter.name }));

  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t("common.nav.editPinned")}</DialogTitle>
          <DialogDescription>
            {t(items.length > 0 ? "common.nav.pinnedDescription" : "common.nav.pinnedEmpty")}
          </DialogDescription>
        </DialogHeader>
        <DialogBody>
          <SortableList
            items={items}
            onMove={(moved, afterId) => pin.mutateAsync({ id: moved, afterId })}
            className="divide-y"
            rowClassName="flex min-h-11 items-center gap-2"
          >
            {({ name, project, id: filterId }, handle) => (
              <>
                {handle}
                <span className="flex min-w-0 flex-1 items-center gap-2 [&>svg]:size-4 [&>svg]:shrink-0">
                  <PinIcon project={project} />
                  <span className="truncate">{name}</span>
                  {project && (
                    <span className="truncate text-muted-foreground text-xs">{project.name}</span>
                  )}
                </span>
                <IconButton
                  edge="end"
                  label={t("common.nav.unpin", { name })}
                  pending={unpin.isPending && unpin.variables === filterId}
                  onClick={() => unpin.mutate(filterId)}
                >
                  <PinOff aria-hidden="true" />
                </IconButton>
              </>
            )}
          </SortableList>
        </DialogBody>
      </DialogContent>
    </Dialog>
  );
}
