import { FileText, Pencil, Search, Terminal } from "lucide-react";
import type { ToolKind } from "./run-steps";

export const toolIcons: Record<ToolKind, typeof FileText> = {
  search: Search,
  edit: Pencil,
  run: Terminal,
  other: FileText,
};
