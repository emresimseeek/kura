import { Link2 } from "lucide-react";
import { useRef, useState } from "react";
import { toast } from "sonner";
import { IconButton } from "@/components/icon-button";
import { t } from "@/i18n";
import { copyShortLink } from "@/lib/short-link";

interface ShareButtonProps {
  /** Path of the Kura page to shorten, e.g. "/w/acme/issue/WEB-1". */
  path: string;
  /** Optional fragment appended to the short URL. */
  hash?: string;
  label?: string;
  className?: string;
}

/** Icon button that copies a short link to the given Kura path in one click. */
export function ShareButton({
  path,
  hash,
  label = t("common.share"),
  className,
}: ShareButtonProps) {
  const [pending, setPending] = useState(false);
  const runningRef = useRef(false);

  return (
    <IconButton
      label={label}
      className={className}
      pending={pending}
      onClick={() => {
        if (runningRef.current) return;
        runningRef.current = true;
        setPending(true);
        // Start copyShortLink synchronously in the click so Safari keeps clipboard permission.
        void copyShortLink(path, hash ? { hash } : undefined)
          .then(
            (copied) => {
              if (copied) toast.success(t("common.linkCopied"));
              else toast.error(t("common.copyFailed"));
            },
            () => toast.error(t("common.copyFailed")),
          )
          .finally(() => {
            runningRef.current = false;
            setPending(false);
          });
      }}
    >
      <Link2 aria-hidden="true" />
    </IconButton>
  );
}
