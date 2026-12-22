import { ScrollArea } from "@/components/layout";
import { NotFound as Missing } from "@/components/not-found";
import { t } from "@/i18n";
import { TopBar } from "./top-bar";

/** A whole screen for an address that leads nowhere. */
export function NotFound() {
  return (
    <>
      <TopBar title={t("common.notFound.bar")} inProject={false} />
      <ScrollArea>
        <Missing />
      </ScrollArea>
    </>
  );
}
