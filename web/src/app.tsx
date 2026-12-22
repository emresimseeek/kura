import { type QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { RouterProvider } from "@tanstack/react-router";
import { useEffect } from "react";
import { Toaster } from "sonner";
import { TooltipProvider } from "@/components/ui/tooltip";
import { t, useLocale } from "@/i18n";
import { useLook } from "@/lib/theme";
import type { router as appRouter } from "@/router";

interface AppProps {
  router: typeof appRouter;
  queryClient: QueryClient;
}

export function App({ router, queryClient }: AppProps) {
  const locale = useLocale();
  const { mode } = useLook();

  useEffect(() => {
    document.documentElement.lang = locale;
  }, [locale]);

  return (
    <QueryClientProvider client={queryClient}>
      <TooltipProvider delayDuration={400}>
        {/* The key renders every text again after a change of language. */}
        <RouterProvider key={locale} router={router} />
        <Toaster
          theme={mode}
          position="bottom-right"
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
