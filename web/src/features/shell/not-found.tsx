import { Link } from "@tanstack/react-router";
import { Compass } from "lucide-react";
import { EmptyState } from "@/components/empty-state";
import { Button } from "@/components/ui/button";
import { t } from "@/i18n";

export function NotFound() {
  return (
    <EmptyState
      icon={Compass}
      title={t("common.notFound.title")}
      description={t("common.notFound.description")}
      className="min-h-[60vh]"
      action={
        <Button asChild variant="outline" size="sm">
          <Link to="/">{t("common.notFound.home")}</Link>
        </Button>
      }
    />
  );
}
