import { RefreshCw } from "lucide-react";
import { useDeliveries, useRetryDelivery } from "@/api/admin";
import { FormError } from "@/components/error-state";
import { Button } from "@/components/ui/button";
import { t } from "@/i18n";
import { formatDateTime } from "@/lib/format";
import { Loaded, Rows, RowText } from "../components/layout";
import { RowsSkeleton } from "../skeletons";

export function Deliveries({ webhookId }: { webhookId: string }) {
  const deliveries = useDeliveries(webhookId);
  const retry = useRetryDelivery(webhookId);
  return (
    <div className="grid gap-3">
      <div>
        <Button
          variant="outline"
          size="sm"
          pending={deliveries.isFetching}
          onClick={() => void deliveries.refetch()}
        >
          <RefreshCw aria-hidden="true" />
          {t("settings.refresh")}
        </Button>
      </div>
      <FormError error={retry.error} />
      <Loaded query={deliveries} skeleton={<RowsSkeleton two rows={4} />}>
        {(data) => (
          <Rows
            items={data}
            rowKey={(delivery) => delivery.id}
            empty={{ title: t("settings.webhooks.noDeliveries") }}
          >
            {(delivery) => (
              <>
                <RowText
                  title={`${t(`settings.webhooks.state.${delivery.state}`)}${delivery.status_code ? ` (${delivery.status_code})` : ""}`}
                  meta={[
                    t(`settings.webhooks.event.${delivery.kind}`),
                    formatDateTime(delivery.created_at),
                    t("settings.webhooks.attempts", { count: delivery.attempts }),
                    delivery.last_error,
                  ]
                    .filter(Boolean)
                    .join(" · ")}
                />
                <Button
                  variant="ghost"
                  size="sm"
                  edge="end"
                  pending={retry.isPending && retry.variables === delivery.id}
                  onClick={() => retry.mutate(delivery.id)}
                >
                  {t("settings.webhooks.retry")}
                </Button>
              </>
            )}
          </Rows>
        )}
      </Loaded>
    </div>
  );
}
