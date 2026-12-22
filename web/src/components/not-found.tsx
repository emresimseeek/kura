import { Link } from "@tanstack/react-router";
import { Compass } from "lucide-react";
import type { ReactNode } from "react";
import { EmptyState } from "@/components/empty-state";
import { Button } from "@/components/ui/button";
import { t } from "@/i18n";

/** What stands in place of a page, an issue or a project that is gone, private or never was. */
export function NotFound({
  title = t("common.notFound.title"),
  description = t("common.notFound.description"),
}: {
  title?: string;
  description?: ReactNode;
}) {
  return (
    <EmptyState
      icon={Compass}
      title={title}
      description={description}
      action={
        <Button asChild variant="outline">
          <Link to="/">{t("common.notFound.home")}</Link>
        </Button>
      }
    />
  );
}
