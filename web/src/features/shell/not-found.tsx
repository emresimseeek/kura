import { use } from "react";
import { ScrollArea } from "@/components/layout";
import { NotFound as Missing } from "@/components/not-found";
import { useDocumentTitle } from "@/hooks/use-document-title";
import { t } from "@/i18n";
import { noTopBar, TopBar, TopBarContext } from "./top-bar";

/** A whole screen for an address that leads nowhere, inside the frame and without it. */
export function NotFound() {
  const framed = use(TopBarContext) !== noTopBar;
  useDocumentTitle(t("common.notFound.bar"));

  if (!framed) {
    return (
      <main className="flex h-full flex-col">
        <Missing heading />
      </main>
    );
  }
  return (
    <>
      <TopBar title={t("common.notFound.bar")} inProject={false} />
      <ScrollArea>
        <Missing />
      </ScrollArea>
    </>
  );
}
