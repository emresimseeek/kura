import type { conversations as english } from "../en/conversations";
import type { Translation } from "../types";

export const conversations: Translation<typeof english> = {
  title: "Konuşmalar",
  "tab.you": "Seni bekliyor",
  "tab.others": "Yanıt bekleniyor",
  "tab.finished": "Biten",
  "tab.all": "Tümü",
  "filter.label": "Konuşmaları filtrele",
  "filter.project": "Proje",
  "filter.allProjects": "Tüm projeler",
  "filter.with": "Kişi ya da agent",
  "filter.from": "Soran",
  "filter.to": "Sorulan",
  "filter.allPeople": "Herkes",
  "filter.clear": "Filtreleri temizle",
  "empty.you": "Şu anda seni bekleyen bir konuşma yok.",
  "empty.others": "Yanıt bekleyen konuşma yok.",
  "empty.finished": "Henüz biten konuşma yok.",
  "empty.all": "Bu workspace'te henüz konuşma yok.",
  "empty.filtered": "Bu filtrelere uyan konuşma yok.",
  "empty.select": "Okumak için bir konuşma seç.",
  "list.label": "Konuşma listesi",
  "list.more": "Daha fazla yükle",
  "list.moreReceivers": "{names} +{count}",
  "list.back": "Konuşmalara dön",
  "messages.label": "Agent mesajları",
  "messages.earlier": "Önceki mesajları yükle",
  "question.yourAgent": "Agent'ın",
  "question.askedBackOther": "Geri soruldu",
  "question.ownPlaceholder": "Kendi cümlenle yaz",
  "question.planLabel": "Plan",
  "question.planPrefix": "Plan: {text}",
  "question.noIssue": "Bağımsız soru",
  "question.readers": "Workspace yöneticileri de bunu okuyabilir.",
  "question.answerShortcut": "Seçenek {number} ile cevapla",
  "question.deliveryNoSession": "Alıcının henüz açık bir oturumu yok.",
  "question.deliveryJustNow": "az önce",
  "question.deliveryNoHookWithHook":
    "{program} {when} etkindi ama wake hook'u yok. Bunu bir sonraki çağrısında görür. Sahibi hook'u Program bağla sayfasında kurar.",
  "question.deliveryNoHookNoSupport":
    "{program} {when} etkindi ve wake hook'u yok. Bunu bir sonraki çağrısında görür.",
  "question.deliveryNoHookUnusedWithHook":
    "{program} için wake hook yok. Bunu bir sonraki çağrısında görür. Sahibi hook'u Program bağla sayfasında kurar.",
  "question.deliveryNoHookUnusedNoSupport":
    "{program} için wake hook yok. Bunu bir sonraki çağrısında görür.",
  "question.deliveryNoHookUnnamedActive":
    "Bir bağlantı {when} etkindi ama wake hook'u yok. Bunu bir sonraki çağrısında görür.",
  "question.deliveryNoHookUnnamed":
    "Alıcının bağlantısında wake hook yok. Bunu bir sonraki çağrısında görür.",
  "question.deliveryAsleepActive":
    "{program} {when} etkindi ve wake hook'u var ama açık bir oturum yok. Bunu bir sonraki çağrısında ya da hook'lu bir oturum açıldığında görür.",
  "question.deliveryAsleepUnused":
    "{program} için wake hook var ama açık bir oturum yok. Bunu bir sonraki çağrısında ya da hook'lu bir oturum açıldığında görür.",
  "question.deliveryAsleepUnnamedActive":
    "Bir bağlantı {when} etkindi ve wake hook'u var ama açık bir oturum yok. Bunu bir sonraki çağrısında ya da hook'lu bir oturum açıldığında görür.",
  "question.deliveryAsleepUnnamed":
    "Alıcının wake hook'u var ama açık bir oturum yok. Bunu bir sonraki çağrısında ya da hook'lu bir oturum açıldığında görür.",
  "question.deliveryNoConnection":
    "Alıcının bu projeye erişebilen bir bağlantısı yok. Bunu Kura'da görür ya da bu proje için bir program bağlayabilir.",
  "question.deliveryUnopenedOne": "1 denemeden sonra açılmadı. Gelen kutusunda kalır.",
  "question.deliveryUnopened": "{tries} denemeden sonra açılmadı. Gelen kutusunda kalır.",
  "actions.openIssue": "Issue'yu aç",
  "actions.copyLink": "Bağlantıyı kopyala",
  "actions.more": "Konuşma işlemleri",
  "state.waiting": "Bekliyor",
  "state.answered": "Yanıtlandı",
  "state.closed": "Kapatıldı",
  "state.withdrawn": "Geri çekildi",
};
