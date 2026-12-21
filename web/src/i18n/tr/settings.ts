import type { settings as english } from "../en/settings";
import type { Translation } from "../types";

export const settings: Translation<typeof english> = {
  back: "Uygulamaya dön",
  menu: "Ayarlar menüsü",
  chooseProject: "Proje",
  chooseWorkspace: "Workspace",

  "group.account": "Hesap",
  "group.workspace": "Workspace",
  "group.project": "Proje",
  "group.admin": "Yönetim",

  "page.profile": "Profil",
  "page.preferences": "Tercihler",
  "page.notifications": "Bildirimler",
  "page.security": "Güvenlik",
  "page.apiKeys": "API key",
  "page.general": "Genel",
  "page.members": "Üyeler",
  "page.agents": "Agent",
  "page.labels": "Label",
  "page.templates": "Sayfa şablonları",
  "page.transfer": "İçe ve dışa aktarma",
  "page.access": "Erişim",
  "page.workflow": "Türler ve durumlar",
  "page.transitions": "Durum geçişleri",
  "page.fields": "Özel alanlar",
  "page.sprints": "Sprint",
  "page.overview": "Genel bakış",
  "page.users": "Kullanıcılar",
  "page.workspaces": "Workspace",
  "page.audit": "Denetim kaydı",
  "page.system": "Sistem",
  "page.settings": "Ayarlar",
  "page.webhooks": "Webhook",
};
