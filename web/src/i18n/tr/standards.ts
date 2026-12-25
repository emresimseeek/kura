import type { standards as english } from "../en/standards";
import type { Translation } from "../types";

export const standards: Translation<typeof english> = {
  // Marks and lists of what is missing
  "check.label": "Standardın istedikleri",
  "check.missing": "Hâlâ eksik:",
  "check.complete": "Standardın istediği her şey var.",
  "check.jump": "Git: {name}",
  "field.unknown": "Bir alan",
  "filter.pages": "Yalnızca eksik sayfalar",
  "filter.noPages": "Eksik sayfa yok",

  // The dialog after a refused change
  "complete.issue": "{key} eksiklerini tamamla",
  "complete.page": "Sayfanın eksiklerini tamamla",
  "complete.step": "{step} / {count}",
  "complete.forStatus": "Bunları doldurunca durum değişecek: {status}",
  "complete.forAgent": "Bunları doldurunca atanacak: {name}",
  "complete.forPublish": "Bunları doldurunca sayfa yayımlanacak.",
  "complete.forText": "Bunları doldurunca metnin kaydedilecek.",
  "complete.forOther": "Standart önce bunları istiyor.",
  "complete.fromDraft": "Kalanlar kaydedilmemiş metninde var. O da birlikte kaydedilecek.",
  "complete.sectionEmpty": "Bu bölüme bir şey yaz.",
  "complete.fieldEmpty": "Bir değer seç.",
  "complete.submit": "Kaydet ve devam et",
  "complete.skip": "Atla",
  "complete.due": "{key} ne zaman bitecek?",
  "complete.forDue":
    "Üzerinde çalışılmaya başlandı ve bu proje bitiş tarihi istiyor. Dürüst bir tahmin yeter.",
  "complete.later": "Şimdi değil",

  // Before an issue is done
  "done.title": "Bitir: {key}",
  "done.missing": "Bitmeden önce şunlar eksik:",
  // Exactly this heading or its translation. The server looks for it.
  "done.heading": "Nasıl kontrol edildi",
  "done.gap.checked": "Nasıl kontrol edildiği yazmıyor.",
  "done.gap.boxes": "{count} kutu hâlâ açık.",
  "done.gap.unmerged": "Henüz merge edilmiş kodu yok.",
  "done.gap.failed": "{change} için build başarısız oldu.",
  "done.gap.other": "İşi yapan agent'tan başka birinin bitirmesi gerekiyor.",
  "done.reason": "Yine de bitir, çünkü",
  "done.reasonHint": "Gerekçe geçmişte kalır.",
  "done.reasonEmpty": "Bir gerekçe yaz.",
  "done.eitherEmpty": "Nasıl kontrol edildiğini ya da bir gerekçe yaz.",
  "done.submit": "Bitir",

  // New issue
  "new.offer": "Yazdıkların duruyor. {type} bölümleri de eklensin mi?",
  "new.adopt": "Bölümleri ekle",
  "new.keep": "Böyle kalsın",
  "new.adopted": "{type} bölümleri metne eklendi.",
  "new.putBack": "Geri al",
  "new.createInBacklog": "Şu durumda oluştur: {status}",
  "new.pageDraft": "Sayfa, zorunlu bölümleri dolana kadar taslak olarak başlar.",
  "transfer.toBacklog": "Şu duruma taşı: {status}",

  // Counts elsewhere
  "sprint.incomplete":
    "Bu sprint'te {count} issue eksik. Durumları değişmeden önce tamamlanmaları gerekir.",
  "import.incomplete": "{count} öğe eksik ve işaretlendi.",

  // Settings: the switch
  "switch.workspace": "Standartları denetle",
  "switch.workspaceHint":
    "Issue'lar backlog'dan çıkmadan ya da bir agent'a atanmadan, wiki sayfaları da yayımlanmadan önce eksiksiz olmalı.",
  "switch.projectHint":
    "Açıkken issue'lar backlog'dan çıkmadan ya da bir agent'a atanmadan, wiki sayfaları da yayımlanmadan önce eksiksiz olmalı.",
  "switch.project": "Bu projede standartları denetle",
  "switch.inheritOn": "Workspace'e uy (açık)",
  "switch.inheritOff": "Workspace'e uy (kapalı)",
  "switch.on": "Açık",
  "switch.off": "Kapalı",
  "switch.offNote": "Standartlar burada kapalı: hiçbir şey istenmez ve yeni issue'lar boş başlar.",
  "switch.offNoteDates":
    "Standartlar burada kapalı: yalnızca tarihler istenir ve yeni issue'lar boş başlar.",
  "switch.confirmTitle": "Standartlar açılsın mı?",
  "switch.confirm": "Standartları aç",
  "switch.counting": "Eksikler sayılıyor",
  "switch.none": "Şu anda eksik bir şey yok.",
  "switch.issues": "{count} issue eksik",
  "switch.pages": "{count} sayfa eksik",
  "switch.keeps":
    "Durumları değişmez, yalnızca işaretlenirler. Her birini bir sonraki durum değişikliğinde tamamlamak gerekir.",

  // Settings: dates of new issues
  "dates.label": "Yeni issue'ların başlangıç ve bitiş tarihi olsun",
  "dates.hint":
    "Tarihi olmayan yeni issue backlog'da bekler. Var olan issue'lar olduğu gibi kalır, ama bir agent birine başlarken bitiş tarihi vermek zorundadır. Alt görevlerden tarih istenmez.",
  "dates.confirm": "Tarih iste",
  "dates.shared": "Bütün workspace için ayarlandı. Bu projeyi dışında bırakmak için kapatın.",
  "dates.left": "Workspace bunu istiyor. Bu proje bunun dışında.",
  "dates.every":
    "Yeni açılanlar dahil bütün projelerde geçerlidir. Bir proje kendi ayarlarından bunun dışında kalabilir.",
  "dates.leftOut": "Dışında kalanlar: {names}.",
  "dates.everyTitle": "Bütün projelerde tarih istensin mi?",
  "dates.newly":
    "Bundan sonra şu projelerde de tarih istenir: {names}. Sonradan açılan her projede de istenir. Yalnızca bundan sonra oluşturulan issue'lar için geçerlidir ve başka bir şey istenmez.",
  "dates.newlyNone":
    "Var olan projeler zaten tarih istiyor ya da bunun dışında, bu yüzden yalnızca sonradan açılan projeler için bir şey değişir.",
  "dates.stopTitle": "Bütün projelerde tarih istemek kapatılsın mı?",
  "dates.stops":
    "Yeni issue'lardan artık tarih istenmez ve eksik tarih işaretleri kalkar. Tarihi kendi ayarıyla isteyen projeler istemeye devam eder.",
  "dates.stop": "Kapat",

  // Settings: the list
  "list.title": "Issue standartları",
  "list.workspaceHint":
    "Bir standart, kendi standardı olmayan her projede aynı adlı issue türü için geçerlidir.",
  "list.projectHint": "Her türde yeni bir issue'nun neyle başladığı ve neye ihtiyaç duyduğu.",
  "list.templates": "Sayfa şablonlarının zorunlu bölümleri ayrıdır.",
  "list.openTemplates": "Sayfa şablonlarını aç",
  "list.empty": "Henüz standart yok",
  "list.emptyHint":
    "Bir issue tipinin backlog'dan çıkmadan önce hangi bölüm veya alanları gerektirdiğini belirlemek için standart oluştur.",
  "list.add": "Yeni standart",
  "list.sections": "{count} zorunlu bölüm",
  "list.fields": "Zorunlu alanlar: {names}",
  "list.done": "Bitmeden önce {count} kural",
  "list.newOnly": "Yalnızca yeni issue'lar",
  "list.nothing": "Zorunlu bir şey yok",
  "source.workspace": "Workspace standardı",
  "source.project": "Kendi standardı",
  "source.none": "Standart yok",
  "source.replace": "Projeye özel standart yaz: {name}",
  "source.follow": "Workspace standardını kullan",
  "source.followTitle": "{name} için workspace standardı kullanılsın mı?",
  "source.followHint": "Projenin bu tür için yazdığı standart silinir.",
  "delete.title": "{name} standardı silinsin mi?",
  "delete.hint": "Issue'ların metni kalır. Bu tür için artık bir şey istenmez.",

  // Settings: the form
  "form.title": "{name} standardı",
  "form.description":
    "Yeni issue'lar bu metinle başlar. Başlığın altındaki metin, oraya ne yazılacağını anlatır.",
  "form.type": "Issue türü",
  "form.typeHint": "Türün projelerdeki adı.",
  "form.body": "Metin",
  "form.edit": "Düzenle",
  "form.preview": "Önizleme",
  "form.previewItem": "Standardı göster: {name}",
  "form.previewEmpty": "Metin boş.",
  "form.sections": "Zorunlu bölümler",
  "form.sectionsHint":
    "Metindeki başlıklar. Bölümde yalnızca yönlendirme metni varsa dolu sayılmaz.",
  "form.noSections": "Bölüm oluşturmak için metne bir başlık ekle.",
  "form.twice": "Bu başlık metinde iki kez var.",
  "form.fields": "Zorunlu alanlar",
  "form.done": "Bitmeden önce",
  "form.doneHint":
    "Kura durumu o zamana kadar tutar. Gerçekten kontrol edilip edilmediğini göremez.",
  "form.done.checked": "Bir bölüm nasıl kontrol edildiğini anlatıyor",
  "form.done.boxes": "Bütün kutular işaretli",
  "form.done.code": "Kod merge edilmiş ve build'i başarısız değil",
  "form.done.codeHint": "Yalnızca repository'si olan projelerde",
  "form.done.other": "İşi yapan agent'ın kendisi bitirmiyor",
  "form.newOnly": "Yalnızca bundan sonra oluşturulan issue'lar",
  "form.newOnlyHint": "Eski issue'lar hiç işaretlenmez ve durdurulmaz.",
  "form.newOnlySince":
    "{date} tarihinden beri oluşturulan issue'lar için geçerli. Daha fazlasını zorunlu yaparsan o andan itibaren yeniden başlar.",
  "form.save": "Standardı kaydet",
  "form.manage": "Zorunlu bölümü olan şablonu yalnızca yönetme yetkisi olanlar değiştirebilir.",
};
