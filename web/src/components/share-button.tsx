import { Link2 } from "lucide-react";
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
  return (
    <IconButton
      label={label}
      className={className}
      onClick={() => {
        void copyShortLink(path, hash ? { hash } : undefined).then((copied) => {
          if (copied) toast.success(t("common.linkCopied"));
          else toast.error(t("common.copyFailed"));
        });
      }}
    >
      <Link2 aria-hidden="true" />
    </IconButton>
  );
}
