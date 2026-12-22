import { type QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { RouterProvider } from "@tanstack/react-router";
import { useEffect } from "react";
import { Toaster } from "sonner";
import { useVersionLine } from "@/api/app-build";
import { NewVersionLine } from "@/components/new-version";
import { TooltipProvider } from "@/components/ui/tooltip";
import { t, useLocale } from "@/i18n";
import { useLook } from "@/lib/theme";
import { cn } from "@/lib/utils";
import type { router as appRouter } from "@/router";

interface AppProps {
  router: typeof appRouter;
  queryClient: QueryClient;
}

export function App({ router, queryClient }: AppProps) {
  const locale = useLocale();
  const { mode } = useLook();
  const line = useVersionLine();

  useEffect(() => {
    document.documentElement.lang = locale;
  }, [locale]);

  return (
    <QueryClientProvider client={queryClient}>
      <TooltipProvider delayDuration={400}>
        {/* The key renders every text again after a change of language. */}
        <div
          className={cn(
            "flex min-h-0 flex-1 flex-col",
            // The line has the free room below the panels in it.
            line && "[--frame-end:0px] [--line:2.75rem]",
          )}
        >
          <RouterProvider key={locale} router={router} />
        </div>
        <NewVersionLine />
        <Toaster
          theme={mode}
          position="bottom-right"
          // Above the line, by the free room that toasts have anyway.
          offset={line ? { bottom: 44 + 24 } : undefined}
          mobileOffset={line ? { bottom: 44 + 16 } : undefined}
          containerAriaLabel={t("common.toasts")}
          toastOptions={{
            classNames: {
              toast: "border-border! bg-popover! font-sans! text-popover-foreground!",
            },
          }}
        />
      </TooltipProvider>
    </QueryClientProvider>
  );
}
