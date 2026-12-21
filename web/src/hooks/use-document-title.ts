import { useEffect } from "react";
import { useInstance } from "@/api/instance";

/** Names the browser tab after the screen and the instance. TopBar does it by itself. */
export function useDocumentTitle(title: string) {
  const { data } = useInstance();
  const name = data?.name || "Kura";
  useEffect(() => {
    document.title = title ? `${title} · ${name}` : name;
  }, [title, name]);
}
