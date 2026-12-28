import { useNavigate } from "@tanstack/react-router";
import { useEffect, useState } from "react";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { isSafeHref, isScreenPath } from "@/components/editor/references";
import { t } from "@/i18n";

const openTab = (href: string) => window.open(href, "_blank", "noopener,noreferrer");

/**
 * Opens the links of the HTML pages in the given frames, which can open none themselves: a screen
 * of Kura here, another site in a new tab after a question. The code of a page is not trusted, so
 * an address counts only right after a click or a key.
 */
export function HtmlPageLinks({
  frames,
  onLeave,
}: {
  frames: () => (HTMLIFrameElement | null)[];
  onLeave: () => void;
}) {
  const navigate = useNavigate();
  const [outside, setOutside] = useState("");
  const [asking, setAsking] = useState(false);

  useEffect(() => {
    const open = (event: MessageEvent) => {
      if (!event.source || !frames().some((frame) => frame?.contentWindow === event.source)) return;
      const { type, href, newTab } = (event.data ?? {}) as Record<string, unknown>;
      if (type !== "kura:open-link" || typeof href !== "string" || !isSafeHref(href)) return;
      if (!navigator.userActivation?.isActive) return;
      const own = href.startsWith(`${window.location.origin}/`)
        ? href.slice(window.location.origin.length)
        : null;
      if (own === null) {
        setOutside(href);
        setAsking(true);
      } else if (newTab || !isScreenPath(own)) {
        openTab(href);
      } else {
        onLeave();
        void navigate({ href: own });
      }
    };
    window.addEventListener("message", open);
    return () => window.removeEventListener("message", open);
  }, [frames, onLeave, navigate]);

  return (
    <ConfirmDialog
      open={asking}
      onOpenChange={setAsking}
      title={t("wiki.html.leaveTitle")}
      description={
        <>
          {t("wiki.html.leaveText")}{" "}
          <span className="break-all font-medium text-foreground">{outside}</span>
        </>
      }
      confirmLabel={t("wiki.html.leaveSubmit")}
      destructive={false}
      onConfirm={() => openTab(outside)}
    />
  );
}
