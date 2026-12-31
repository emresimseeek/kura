import type { imports as english } from "../en/import";
import type { Translation } from "../types";

export const imports: Translation<typeof english> = {
  title: "Markdown içe aktar",
  section: "Wiki içe aktar",
  hint: "Bir Markdown dosyası bir sayfa olur. İçinde birkaç dosya olan ZIP, sayfa ağacına dönüşür.",
  file: "Markdown ya da ZIP dosyası",
  fileHint: "En fazla {size}.",
  wiki: "Wiki",
  place: "Yer",
  "place.new": "Yeni bir sayfanın altına",
  "place.newNamed": "Yeni bir sayfanın altına: {name}",
  "place.top": "En üst düzeye",
  "place.below": "{title} altına",
  preview: "Önizleme",
  back: "Geri",
  tree: "Import'taki sayfalar",
  expand: "{title} altındaki sayfalar",
  pages: { one: "{count} sayfa", other: "{count} sayfa" },
  pagesAndFiles: "{pages}, {files}",
  files: { one: "{count} dosya", other: "{count} dosya" },
  missing: { one: "{count} link'in hedefi yok", other: "{count} link'in hedefi yok" },
  leftOut: { one: "{count} dosya alınmayacak", other: "{count} dosya alınmayacak" },
  more: { one: "ve {count} tane daha", other: "ve {count} tane daha" },
  wikiLinks: {
    one: "[[Sayfa]] biçimindeki {count} link metin olarak kalır",
    other: "[[Sayfa]] biçimindeki {count} link metin olarak kalır",
  },
  settings: {
    one: "{count} sayfanın başında ayarlar var. Yalnızca başlık, simge ve durum alınır",
    other: "{count} sayfanın başında ayarlar var. Yalnızca başlık, simge ve durum alınır",
  },
  confirmed: {
    one: "{count} sayfa onaylanmıştı. Burada henüz kimse onaylamadı",
    other: "{count} sayfa onaylanmıştı. Burada henüz kimse onaylamadı",
  },
  submit: { one: "{count} sayfayı içe aktar", other: "{count} sayfayı içe aktar" },
  done: { one: "{count} sayfa içe aktarıldı", other: "{count} sayfa içe aktarıldı" },
  "reason.unused": "Hiçbir sayfa kullanmıyor",
  "reason.hidden": "Gizli",
  "reason.too_large": "Çok büyük",
  "reason.not_text": "UTF-8 metin değil",
  "reason.name": "Yolu ZIP'in dışına çıkıyor",
  "reason.encoding": "Adı UTF-8 değil",
  "reason.deep": "Yolu çok derin ya da çok uzun",
  "reason.twice": "ZIP'te iki kez var",
  "reason.link": "Başka bir dosyaya link",
  "reason.encrypted": "Şifreli",
  "reason.broken": "Bozuk",

  // Jira import
  "jira.section": "Jira'dan içe aktar",
  "jira.sectionHint":
    "Bir Jira projesini arka planda yeni ve gizli bir projeye taşı. Issue numaraları, yorumlar, sprint'ler, süre kayıtları ve link'ler korunur.",
  "jira.open": "Jira'dan içe aktar",
  "jira.title": "Jira'dan içe aktar",
  "jira.backToList": "Tüm Jira import'ları",
  "jira.restricted":
    "Jira'dan içe aktarmak için bu workspace'te proje oluşturma yetkisine ihtiyacın var.",
  "jira.leaveNote": "Bu ekrandan istediğin zaman çıkabilirsin. İlerleme arka planda sürer.",
  "jira.step.connect": "Bağlan",
  "jira.step.projects": "Proje",
  "jira.step.check": "Kontrol ve eşleştirme",
  "jira.step.run": "İlerleme",
  "jira.step.report": "Rapor",

  "jira.savedConnections": "Bağlantılar",
  "jira.recentRuns": "Son kontroller ve import'lar",
  "jira.noRuns": "Henüz Jira import'u yok.",
  "jira.newConnection": "Başka bir Jira bağla",
  "jira.useConnection": "Proje seç",
  "jira.tokenSaved": "Token kayıtlı",
  "jira.tokenExpires": "Token bitişi: {date}",
  "jira.tokenMissing": "Kayıtlı token yok",
  "jira.removeConnection": "Bağlantıyı kaldır",
  "jira.removeConnectionTitle": "Bu Jira bağlantısı kaldırılsın mı?",
  "jira.removeConnectionHint":
    "Kayıtlı token hemen silinir ve bu bağlantıdaki etkin import'lar durur. Bitmiş raporlar ve içe aktarılan projeler kalır.",
  "jira.removeToken": "Token'ı kaldır",
  "jira.deleteRun": "Sil",
  "jira.deleteRunTitle": "Bu import kaydı silinsin mi?",
  "jira.deleteRunHint":
    "Kayıt ve notları kaldırılır. İçe aktarılmış proje ve issue'lar Kura'da kalır.",
  "jira.mode.dry_run": "Kontrol",
  "jira.mode.import": "Import",
  "jira.openRun": "Aç",
  "jira.openProject": "{key} projesini aç",

  "jira.state.running": "Çalışıyor",
  "jira.state.waiting": "Bekliyor",
  "jira.state.stopped": "Durduruldu",
  "jira.state.failed": "Başarısız",
  "jira.state.done": "Bitti",
  "jira.waitingUntil": "Jira beklememizi istedi. {time} sonrasında devam edecek.",

  "jira.stopReason.user": "Bir kişi tarafından durduruldu.",
  "jira.stopReason.no_progress": "24 saat boyunca yeni kayıt gelmediği için durduruldu.",
  "jira.stopReason.auth_failed":
    "Jira token'ı reddetti. Aşağıya yeni bir token gir, sonra import'a devam et.",
  "jira.stopReason.no_access":
    "Başlatan hesabın artık bu workspace ya da projeye erişimi yok. Erişimi geri verip devam et.",
  "jira.stopReason.access_lost":
    "Bu import'u başlatan kişinin erişimi kalmadı. Proje oluşturabilen bir hesapla devam et.",
  "jira.stopReason.token_missing":
    "Bu bağlantı için etkin bir token kayıtlı değil. Aşağıya yeni bir token gir, sonra devam et.",
  "jira.stopReason.connection_deleted":
    "Bağlantı silindi. Yeni bir import çalıştırmak için Jira'ya yeniden bağlan.",
  "jira.stopReason.source_missing": "Bu import kaynağı bu sunucuda kullanılamıyor.",
  "jira.stopReason.address_blocked":
    "Sunucu bu adresi reddetti. Tam host:port değerlerini KURA_IMPORT_PRIVATE_HOSTS ayarına yazıp Kura'yı yeniden başlat (bulut metadata adresleri her zaman engellenir).",
  "jira.stopReason.redirect_refused":
    "Jira bir yönlendirme döndürdü; yönlendirmeler izlenmez. Nihai adresle yeniden bağlan.",
  "jira.stopReason.key_taken":
    "Proje oluşturulmadan önce bu key'i başka bir proje aldı. Yeni bir kontrol başlatıp başka bir key seç.",
  "jira.stopReason.too_large":
    "Projede 500'den fazla durum, 200'den fazla issue türü ya da 5.000'den fazla sürüm var. Kullanılmayanları Jira'da kaldırıp yeni bir kontrol başlat.",
  "jira.stopReason.not_implemented": "Bu import adımı bu sunucuda kullanılamıyor.",
  "jira.stopReason.failed": "Import bir hata nedeniyle durdu. Yeniden denemek için devam et.",

  "jira.connect.title": "Jira'ya bağlan",
  "jira.connect.hint":
    "Bu taşıma için kısa süreli, salt okunur bir token oluştur ve sonrasında iptal et. Token şifreli saklanır ve bir daha gösterilmez.",
  "jira.connect.kind": "Jira türü",
  "jira.connect.kind.jira_cloud": "Jira Cloud",
  "jira.connect.kind.jira_server": "Kendi barındırılan Jira (Data Center / Server)",
  "jira.connect.address": "Jira adresi",
  "jira.connect.addressPlaceholder.cloud": "https://siten.atlassian.net",
  "jira.connect.addressPlaceholder.server": "https://jira.example.com",
  "jira.connect.addressHint":
    "Genel https adresleri varsayılan olarak çalışır. Özel adresler veya düz http için KURA_IMPORT_PRIVATE_HOSTS ayarında tam host:port değerleri gerekir.",
  "jira.connect.account": "E-posta adresi",
  "jira.connect.accountHint": "Jira Cloud basic authentication için gerekli.",
  "jira.connect.token": "Token",
  "jira.connect.tokenLabel.cloud": "API token",
  "jira.connect.tokenLabel.server": "Kişisel erişim token'ı",
  "jira.connect.tokenHint": "Gönderildikten sonra bir daha doldurulmaz.",
  "jira.connect.submit": "Bağlan ve projeleri getir",
  "jira.replaceToken.title": "Token'ı yenile",
  "jira.replaceToken.hint":
    "{address} için yeni bir token gir. Eski değer değiştirilir ve bir daha gösterilmez.",
  "jira.replaceToken.submit": "Token'ı kaydet",
  "jira.replaceToken.saved": "Yeni token kaydedildi.",

  "jira.projects.title": "Bir Jira projesi seç",
  "jira.projects.hint": "Kontrol, Kura'da hiçbir şey oluşturmadan projeyi okur.",
  "jira.projects.empty": "Bu token'ın görebildiği proje yok.",
  "jira.projects.archived": "Arşivlenmiş",
  "jira.projects.keyIssue.invalid":
    "{key} key'i Kura'da kullanılamaz. {suggested} kullan ya da başka bir key seç.",
  "jira.projects.keyIssue.taken":
    "{key} key'i başka bir proje tarafından kullanılıyor veya kullanıldı. {suggested} kullan ya da başka bir key seç.",
  "jira.projects.targetKey": "Hedef proje key'i",
  "jira.projects.targetKeyHint": "Harfle başlayan 2 ile 10 arası harf ve rakam.",
  "jira.projects.check": "Kontrol başlat",
  "jira.projects.checking": "Kontrol başlatılıyor…",
  "jira.projects.refresh": "Projeleri yenile",

  "jira.dryRun.checking": "Jira okunuyor ve kontrol sonucu hazırlanıyor…",
  "jira.dryRun.ready": "Yeni ve gizli bir projeye aktarmaya hazır.",
  "jira.dryRun.blocked": "Import'u başlatmadan önce aşağıdaki engelleri düzelt.",
  "jira.dryRun.countsTitle": "Bulunanlar",
  "jira.dryRun.count.issues": "Issue",
  "jira.dryRun.count.restricted_issues": "Kısıtlı issue (dışarıda bırakıldı)",
  "jira.dryRun.count.comments": "Yorum",
  "jira.dryRun.count.internal_comments": "İç yorum",
  "jira.dryRun.count.restricted_comments": "Kısıtlı yorum (dışarıda bırakıldı)",
  "jira.dryRun.count.worklogs": "Süre kaydı",
  "jira.dryRun.count.links": "Link",
  "jira.dryRun.count.cross_project_links": "Başka projeye link",
  "jira.dryRun.count.files": "Dosya",
  "jira.dryRun.count.file_bytes": "Dosya boyutu",
  "jira.dryRun.count.disk_free": "Boş disk alanı",
  "jira.dryRun.count.labels": "Label",
  "jira.dryRun.count.components": "Bileşen",
  "jira.dryRun.count.versions": "Sürüm",
  "jira.dryRun.count.sprints": "Sprint",
  "jira.dryRun.count.watchers": "İzleyici (yalnızca sayı)",
  "jira.dryRun.count.votes": "Oy (yalnızca sayı)",

  "jira.dryRun.refused": "{count} engellenen veya reddedilen öğe",
  "jira.dryRun.leftOut": "{count} dışarıda bırakılan öğe",
  "jira.dryRun.warnings": "{count} uyarı",
  "jira.dryRun.outsideSection": "Dış kaynaklı içerik",
  "jira.dryRun.outsideTitle": "Bu Jira'da yalnızca kendi ekibimiz yazdı",
  "jira.dryRun.outsideHint":
    "Kapalıyken tüm içe aktarılan issue'lar dış kaynaklı işaretlenir ve hiçbir agent kendiliğinden başlamaz. Açıkken yalnızca müşteri ve servis projesi issue'ları işaretli kalır.",
  "jira.dryRun.creditOthersTitle": "Başkalarının işini kendi hesaplarına yaz",
  "jira.dryRun.creditOthersHint":
    "Kapalıyken yalnızca kendi işlerin hesabına yazılır ve diğer adlar içe aktarılmış metin olarak kalır. Açıkken eşleşen kişiler issue, yorum ve süre kayıtlarında kendi adlarıyla görünür.",
  "jira.dryRun.addToProjectHint":
    "Eşleşen kişileri yeni gizli projeye ekler ki atamaları korunsun. Kapalıyken adları Jira'daki atanan alanına metin olarak yazılır.",
  "jira.dryRun.addToProjectLabel": "Projeye ekle",
  "jira.dryRun.addToProjectViewer": "İzleyiciler atama için projeye eklenemez.",
  "jira.dryRun.start": "Import'u başlat",
  "jira.dryRun.saveMapping": "Eşleştirmeyi kaydet",
  "jira.dryRun.mappingSaved": "Eşleştirme kaydedildi.",
  "jira.dryRun.unsaved": "Eşleştirme değişikliklerini uygulamak için kaydet ya da başlat.",
  "jira.dryRun.targetKey": "Kura'daki proje key'i",
  "jira.dryRun.targetKeyHint":
    "Mevcut issue numaraları korunur. {source} referansları yeni key'e çevrilir.",
  "jira.dryRun.includeHistory": "Ham issue geçmişini sıkıştırılmış dosya olarak sakla",
  "jira.dryRun.includeHistoryHint":
    "Jira'dan taşındı wiki sayfasına e-posta adresleri ve kısıtlı issue'lar olmadan eklenir.",

  "jira.map.title": "Eşleştirme",
  "jira.map.types": "Issue türleri",
  "jira.map.statuses": "Durumlar",
  "jira.map.statusesAdded": "Otomatik eklendi",
  "jira.map.priorities": "Öncelikler",
  "jira.map.priorityMerged": "{priority} olarak birleştirildi: {names}",
  "jira.map.fields": "Özel alan seçimleri",
  "jira.map.pointsField": "Story points alanı",
  "jira.map.startDateField": "Başlangıç tarihi alanı",
  "jira.map.leaveEmpty": "Boş bırak",
  "jira.map.customFields": "Özel alanlar",
  "jira.map.fieldMode.direct": "Alınacak",
  "jira.map.fieldMode.as_text": "Metin olarak alınacak",
  "jira.map.fieldMode.unsupported": "Alınmayacak",
  "jira.map.level.epic": "Epic",
  "jira.map.level.standard": "Standart",
  "jira.map.level.subtask": "Alt görev",
  "jira.map.levelHint": "En az bir issue türü Standart olmalı.",

  "jira.people.title": "Kişiler",
  "jira.people.empty": "Görünen issue'larda kimse yer almadı.",
  "jira.people.counts": "Issue: {issues} · Yorum: {comments} · Süre kaydı: {worklogs}",
  "jira.people.keepAsText": "Adı metin olarak tut",
  "jira.people.thisIsMe": "Bu benim",
  "jira.people.accountFor": "{name} için Kura hesabı",
  "jira.people.emailMissing": "Jira e-posta vermedi",
  "jira.people.emailMasked": "Jira'da maskelenmiş e-posta",
  "jira.people.reason.email_match": "Doğrulanmış e-posta eşleşiyor",
  "jira.people.reason.own_account": "Kendi hesabınla eşleşiyor",
  "jira.people.reason.email_unverified": "E-posta Kura'da doğrulanmamış",
  "jira.people.reason.not_member": "Bu workspace'in etkin üyesi değil",
  "jira.people.reason.disabled": "Hesap devre dışı",
  "jira.people.reason.requires_browser_manager": "Tarayıcıda workspace yöneticisi gerekir",
  "jira.people.reason.manual": "Elle eşleştirildi",
  "jira.people.reason.unmatched": "İçe aktarılmış metin olarak kalır",
  "jira.people.reason.email_missing": "İçe aktarılmış metin olarak kalır",
  "jira.people.reason.email_masked": "İçe aktarılmış metin olarak kalır",

  "jira.progress.title": "Import ilerlemesi",
  "jira.progress.line": "{done} / {total}",
  "jira.progress.stop": "Durdur",
  "jira.progress.resume": "Devam et",
  "jira.progress.kind.issues": "Issue",
  "jira.progress.kind.comments": "Yorum",
  "jira.progress.kind.worklogs": "Süre kaydı",
  "jira.progress.kind.links": "Link",
  "jira.progress.kind.files": "Dosya",
  "jira.progress.kind.sprints": "Sprint",
  "jira.progress.kind.releases": "Release",

  "jira.report.title": "Import raporu",
  "jira.report.secondRun": "İkinci çalışma",
  "jira.report.summary": "{source} kaynağından {target} projesine aktarıldı.",
  "jira.report.incomplete": "{count} issue henüz proje standartlarını karşılamıyor.",
  "jira.report.vouched": "Yalnızca servis projesi ve müşteri issue'ları dış kaynaklı işaretlendi.",
  "jira.report.withheld":
    "Diğer kişilere iş yazmayı yalnızca tarayıcıdaki workspace yöneticisi yapabilir. Diğer adlar içe aktarılmış metin olarak kaldı.",
  "jira.report.col.kind": "Tür",
  "jira.report.col.jira": "Jira",
  "jira.report.col.imported": "Alınan",
  "jira.report.col.existing": "Mevcut",
  "jira.report.col.skipped": "Atlanan",
  "jira.report.col.difference": "Fark",
  "jira.report.row.issues": "Issue",
  "jira.report.row.comments": "Yorum",
  "jira.report.row.worklogs": "Süre kaydı",
  "jira.report.row.links": "Link",
  "jira.report.row.remote_links": "Web link",
  "jira.report.row.statuses": "Durum",
  "jira.report.row.types": "Tür",
  "jira.report.row.custom_fields": "Özel alan",
  "jira.report.row.labels": "Label",
  "jira.report.row.releases": "Release",
  "jira.report.row.sprints": "Sprint",
  "jira.report.row.files": "Dosya",
  "jira.report.row.history": "Geçmiş kaydı",
  "jira.report.differences": "Farklar ve notlar",
  "jira.report.noDifferences": "Tüm sayılar fark olmadan eşleşiyor.",
  "jira.report.restrictedKeys": "Dışarıda bırakılan {count} kısıtlı issue key'i",
  "jira.report.restrictedHint":
    "Yalnızca sen ve proje yöneticileri görür. Başlık ve içerikler hiç saklanmadı.",
  "jira.report.rerun": "Yeniden çalıştır",
  "jira.report.rerunHint":
    "Jira'daki yenileri ekler. Mevcut issue'lar değişmez, silinen issue'lar yeniden oluşturulmaz.",
  "jira.report.relatesLinks": "relates olarak alınan link türleri",
  "jira.report.priorityMerges": "Birleştirilen öncelikler",

  "jira.error.keyTaken":
    "Başka bir proje bu key'i kullanıyor veya kullandı. Başka bir proje key'i seç.",
  "jira.error.keyTakenSuggested":
    "Başka bir proje bu key'i kullanıyor veya kullandı. {key} kullan ya da başka bir proje key'i seç.",
  "jira.error.noStandardType":
    "Bir projede en az bir Standart issue türü gerekir. Bir issue türünü Standart yapıp yeniden dene.",
  "jira.error.rateLimited":
    "Jira yanıt vermeden önce beklememizi istedi. Biraz bekleyip yeniden dene.",
  "jira.error.noSpace":
    "Sunucuda bu projenin ek dosyaları için yeterli boş disk alanı yok. Yer açıp yeniden dene.",
  "jira.error.forbidden":
    "Bu seçeneği yalnızca tarayıcıdaki workspace yöneticisi kullanabilir. Yönetici seçeneklerini kapat ya da bir yöneticiden iste.",
  "jira.error.sessionRequired":
    "Bu seçenek bir workspace yöneticisinin tarayıcı oturumunu gerektirir.",

  "jira.refusal.key_invalid":
    "{key} key'i kullanılamaz. Harfle başlayan 2 ile 10 arası harf ve rakam gir.",
  "jira.refusal.key_invalidSuggested":
    "{key} key'i kullanılamaz. {suggested} kullan ya da harfle başlayan 2 ile 10 arası harf ve rakam gir.",
  "jira.refusal.key_taken":
    "Başka bir proje {key} key'ini kullanıyor veya kullandı. Başka bir proje key'i seç.",
  "jira.refusal.key_takenSuggested":
    "Başka bir proje {key} key'ini kullanıyor veya kullandı. {suggested} kullan ya da başka bir proje key'i seç.",
  "jira.refusal.no_standard_type":
    "Bir projede en az bir Standart issue türü gerekir. Aşağıda bir issue türünü Standart yap.",
  "jira.refusal.issues_limit": "Bu proje 100.000 issue import sınırını aşıyor.",
  "jira.refusal.items_limit":
    "Bu proje yorum, süre kaydı, link ve dosyalarda 1.000.000 öğe sınırını aşıyor.",
  "jira.refusal.issue_too_large": "Boyut veya öğe sınırını aşan issue'lar atlanacak.",
  "jira.refusal.issue_too_largeCount": "{count} issue boyut veya öğe sınırını aştı ve atlanacak.",
  "jira.refusal.file_too_large":
    "{target} dosyası yükleme boyut sınırını aşıyor ve dışarıda bırakılacak.",
  "jira.refusal.no_space":
    "Sunucudaki boş disk alanı, kopyalanacak ek dosyaların toplam boyutundan küçük.",
  "jira.refusal.label_too_long": "{target} label'ı 80 karakteri aşıyor ve dışarıda bırakılacak.",
  "jira.refusal.field_too_many_options":
    "{target} alanında 500'den fazla seçim seçeneği var; fazladan seçenekler dışarıda bırakılacak.",
  "jira.refusal.option_too_long":
    "{target} alanında {count} seçenek 100 karakteri aşıyor ve kısaltılacak.",
  "jira.refusal.estimate_out_of_range":
    "{count} issue'da story points değeri 0'ın altında veya 1.000.000'un üzerinde.",
  "jira.refusal.start_after_due": "{count} issue'da başlangıç tarihi bitiş tarihinden sonra.",

  "jira.dryRun.item.archived_issues":
    "Arşivlenmiş Jira issue'ları arama uç noktaları tarafından okunmaz.",
  "jira.dryRun.item.workflows": "İş akışları içe aktarılmaz; her durum değişikliğine izin verilir.",
  "jira.dryRun.item.roles_and_permissions":
    "Proje rolleri ve izin şemaları içe aktarılmaz; yeni proje gizlidir.",
  "jira.dryRun.item.project_lead": "Proje lideri yalnızca bildirilir, içe aktarılmaz.",
  "jira.dryRun.item.restricted_issues":
    "Güvenlik düzeyi olan issue'lar dışarıda bırakılır. Yalnızca key'leri import raporunda yer alır.",
  "jira.dryRun.item.restricted_comments": "Görünürlük kısıtı olan yorumlar dışarıda bırakılır.",
  "jira.dryRun.item.restricted_worklogs":
    "Görünürlük kısıtı olan süre kayıtları dışarıda bırakılır.",
  "jira.dryRun.item.restricted_files":
    "Yalnızca kısıtlı yorum veya süre kayıtlarında kullanılan dosyalar dışarıda bırakılır.",
  "jira.dryRun.item.unmatched_restricted_files":
    "Kısıtlı medya referansı bulunan issue'larda görünürlüğü kanıtlanamayan dosyalar güvenlik için dışarıda bırakıldı.",
  "jira.dryRun.item.missing_issues":
    "Kontrol sırasında silinen veya taşınan issue'lar dışarıda bırakıldı.",
  "jira.dryRun.item.links_to_left_out_issues":
    "Kısıtlı, çok büyük veya silinen issue'lara giden link'ler dışarıda bırakılır.",
  "jira.dryRun.item.parent_left_out":
    "Kısıtlı, çok büyük, silinen veya harici issue'lara giden üst/epic bağlantıları dışarıda bırakılır.",
  "jira.dryRun.item.component_leads_descriptions":
    "Bileşen liderleri ve açıklamaları yalnızca bildirilir.",
  "jira.dryRun.item.remaining_estimate": "Kalan süre tahminleri içe aktarılmaz.",
  "jira.dryRun.item.earlier_sprints":
    "Birden fazla sprint'e bağlı issue'lardaki önceki sprint'ler yalnızca bildirilir.",
  "jira.dryRun.item.remote_links_dropped":
    "http/https olmayan veya 2.000 baytı aşan web link'leri dışarıda bırakılır.",
  "jira.dryRun.item.watchers": "İzleyiciler yalnızca sayılır, abone yapılmaz.",
  "jira.dryRun.item.votes": "Oylar yalnızca sayılır.",
  "jira.dryRun.item.missing_sprints": "Sprint'ler Jira'da bulunamadı (404).",
  "jira.dryRun.item.unknown_text_node":
    "Bilinmeyen metin düğümü veya makro ({name}) okunabilir metin olarak korundu.",
  "jira.dryRun.item.resolution_date_not_done":
    "Bitti durumunda olmayan issue'ların bitiş tarihleri dışarıda bırakılır.",
  "jira.dryRun.item.unsupported_custom_field": "Özel alan {name} ({schema}) içe aktarılmaz.",
  "jira.dryRun.item.server_no_internal_comment_mark":
    "Kendi barındırılan Jira iç servis projesi yorumlarını işaretlemediği için ayırt edilemez.",
  "jira.dryRun.item.project_archived": "Bu Jira projesi arşivlenmiş.",
  "jira.dryRun.item.multiple_active_sprints":
    "Yalnızca en son başlayan aktif sprint aktif kalır; diğerleri planlı olur.",
  "jira.dryRun.item.subtasks_promoted":
    "Üst issue'su dışarıda bırakılan alt görevler üst issue olmadan ilk standart türe döner.",
  "jira.dryRun.item.text_truncated": "500.000 baytı aşan metinler kırpıldı.",
  "jira.dryRun.item.text_depth_exceeded": "100 düzeyden derin iç içe metinler düzleştirildi.",
  "jira.dryRun.item.title_too_long": "300 karakteri aşan issue başlıkları kısaltılacak.",
  "jira.dryRun.item.worklog_duration":
    "1 saniye ile 31 gün dışındaki süre kayıtları atlanacak veya bildirilecek.",
  "jira.dryRun.item.no_rank_field":
    "Jira sıralama değeri bulunamadı; backlog sırası issue numarasını izleyecek.",
  "jira.dryRun.item.internal_comments":
    'İç Jira servis yorumları "Internal comment in Jira" ile başlayacak.',
  "jira.dryRun.item.label_case_merged":
    "Yalnızca büyük/küçük harf farkı olan label'lar Kura'da tek label olarak birleşir.",
  "jira.dryRun.item.epic_above_epic": "Epic'ten epic'e üst bağlantılar relates link'ine dönüşür.",
  "jira.dryRun.item.field_text_overflow":
    "5.000 baytı aşan özel alan metinleri açıklamanın sonundaki bir bölüme taşınır.",

  "jira.report.diff.restricted_issues":
    "Güvenlik düzeyi olan issue'lar dışarıda bırakıldı. Key'leri aşağıda listelenir.",
  "jira.report.diff.too_large_issues":
    "Boyut veya öğe sınırlarını aşan issue'lar dışarıda bırakıldı.",
  "jira.report.diff.missing_issues":
    "Import sırasında silinen veya taşınan issue'lar dışarıda bırakıldı.",
  "jira.report.diff.issues_limit":
    "Import 100.000 issue sınırında durdu; kalan issue'lar dışarıda bırakıldı.",
  "jira.report.diff.items_limit":
    "Import 1.000.000 öğe sınırında durdu; kalan issue'lar dışarıda bırakıldı.",
  "jira.report.diff.deleted_here":
    "Önceden içe aktarılıp Kura'da silinen issue'lar yeniden oluşturulmadı.",
  "jira.report.diff.issue_changed_since":
    "Önceden içe aktarılan issue'lar önceki çalışmadan sonra Jira'da değişti; Kura kopyaları değişmedi.",
  "jira.report.diff.issue_renumbered":
    "Jira numarası Kura'da dolu olan issue'lar bir sonraki boş numarayı aldı.",
  "jira.report.diff.restricted_comments": "Görünürlük kısıtı olan yorumlar dışarıda bırakıldı.",
  "jira.report.diff.internal_comments":
    'İç Jira servis yorumları "Internal comment in Jira" ile başlar.',
  "jira.report.diff.restricted_worklogs":
    "Görünürlük kısıtı olan süre kayıtları dışarıda bırakıldı.",
  "jira.report.diff.worklog_duration":
    "1 saniye ile 31 gün dışındaki süre kayıtları dışarıda bırakıldı.",
  "jira.report.diff.epic_as_relates": "Epic'ten epic'e üst bağlantılar relates link'ine dönüştü.",
  "jira.report.diff.subtasks_promoted":
    "Üst issue'su dışarıda bırakılan alt görevler üst issue olmadan standart issue'ya dönüştü.",
  "jira.report.diff.parent_left_out":
    "Dışarıda bırakılan veya döngü oluşturan üst bağlantılar dışarıda bırakıldı.",
  "jira.report.diff.links_left_out":
    "Dışarıda bırakılan issue'lara giden link'ler dışarıda bırakıldı.",
  "jira.report.diff.cross_project_links_waiting":
    "Diğer proje içe aktarılana kadar başka projeye giden link'ler bir Jira link yer tutucusu korur.",
  "jira.report.diff.cross_project_links_resolved":
    "Başka projeye giden link'ler aynı workspace'teki içe aktarılan issue'lara bağlandı.",
  "jira.report.diff.remote_links_dropped":
    "http/https olmayan veya 2.000 baytı aşan web link'leri dışarıda bırakıldı.",
  "jira.report.diff.demoted_sprints":
    "Kura tek aktif sprint'e izin verdiği için fazladan aktif sprint'ler planlı yapıldı.",
  "jira.report.diff.earlier_sprints":
    "Birden fazla sprint'e bağlı issue'lardaki önceki sprint'ler atanmadı.",
  "jira.report.diff.resolution_date_not_done":
    "Bitti durumunda olmayan issue'ların bitiş tarihleri dışarıda bırakıldı.",
  "jira.report.diff.field_text_overflow":
    "5.000 baytı aşan özel alan metinleri açıklamanın sonundaki bölümlere taşındı.",
  "jira.report.diff.estimate_out_of_range":
    "0 ile 1.000.000 dışındaki story points değerleri boş bırakıldı.",
  "jira.report.diff.start_after_due": "Bitiş tarihinden sonraki başlangıç tarihleri boş bırakıldı.",
  "jira.report.diff.title_too_long": "300 karakteri aşan issue başlıkları kısaltıldı.",
  "jira.report.diff.text_truncated": "500.000 baytı aşan metinler kırpıldı.",
  "jira.report.diff.text_depth_exceeded": "100 düzeyden derin iç içe metinler düzleştirildi.",
  "jira.report.diff.label_too_long": "80 karakteri aşan label'lar dışarıda bırakıldı.",
  "jira.report.diff.assignees_as_text":
    'Eşleşmeyen veya proje erişimi olmayan atananlar "Assignee in Jira" alanına yazıldı.',
  "jira.report.diff.watchers": "İzleyiciler yalnızca sayıldı, abone yapılmadı.",
  "jira.report.diff.votes": "Oylar yalnızca sayıldı.",
  "jira.report.diff.credit_withheld":
    "Başkalarının hesabına iş yazmayı yalnızca tarayıcıdaki workspace yöneticisi yapabilir; diğer adlar metin olarak tutuldu.",
  "jira.report.diff.no_rank_field":
    "Jira sıralama değeri bulunamadı; backlog sırası issue numarasını izliyor.",
  "jira.report.diff.files_pending": "Ek dosya indirme bu import adımına dahil değil.",
  "jira.report.diff.restricted_files":
    "Yalnızca kısıtlı yorum veya süre kayıtlarında kullanılan dosyalar dışarıda bırakıldı.",
  "jira.report.diff.unmatched_restricted_files":
    "Görünürlüğü kanıtlanamayan dosyalar güvenlik için dışarıda bırakıldı.",
  "jira.report.diff.file_too_large":
    "Bu sunucunun yükleme sınırını aşan dosyalar dışarıda bırakıldı.",
  "jira.report.diff.file_missing": "Jira'da artık bulunmayan dosyalar dışarıda bırakıldı.",
  "jira.report.diff.file_refused":
    "Adresi reddedilen, redirect'i olan veya indirmesi reddedilen dosyalar dışarıda bırakıldı.",
  "jira.report.diff.file_failed": "Birkaç denemede indirilemeyen dosyalar dışarıda bırakıldı.",
  "jira.report.diff.history_line_too_large":
    "Yükleme sınırını aşan geçmiş kayıtları dışarıda bırakıldı.",
  "jira.report.diff.history_items_left_out":
    "Geçmişte, dışarıda bırakılan bir şeyin adını verebilecek değişiklikler kaydedilmedi.",
  "jira.report.diff.history_missing":
    "Jira bu issue'ların değişiklik geçmişini artık vermiyor; key'leri import notlarında.",
  "jira.report.diff.priority_merged": "{priority} olarak birleştirilen öncelikler: {names}",
  "jira.report.diff.relates_link_type": '"{name}" Jira link türü relates oldu.',
};
