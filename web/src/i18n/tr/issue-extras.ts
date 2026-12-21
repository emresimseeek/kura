import type { extras as en } from "../en/issue-extras";
import type { Translation } from "../types";

export const extras: Translation<typeof en> = {
  "urls.title": "Bağlantılar ve pull request'ler",
  "urls.empty": "Henüz bağlantı ya da pull request yok.",
  "urls.add": "Bağlantı ekle",
  "urls.address": "Adres",
  "urls.name": "Başlık",
  "urls.kind": "Tür",
  "urls.state": "Durum",
  "urls.edit": "Düzenle: {name}",
  "urls.remove": "Bağlantıyı kaldır",
  "urls.removeNamed": "Kaldır: {name}",
  "urls.removeDescription": "{name} bu issue'dan kaldırılır.",
  "kind.link": "Bağlantı",
  "kind.pull_request": "Pull request",
  "pr.label": "Pull request",
  "pr.open": "Açık",
  "pr.draft": "Taslak",
  "pr.merged": "Merge edildi",
  "pr.closed": "Kapalı",
  checklist: "{total} maddenin {done} tanesi tamam",
  "duplicate.action": "Çoğalt",
  "duplicate.done": "{key} olarak kopyalandı",
  "timer.elapsed": "Çalışan sayacın süresi",
  "timer.stop": "{key} sayacını durdur",
};
