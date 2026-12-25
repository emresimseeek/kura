/**
 * What the server says about something that is not valid, as it says it, and in Turkish. {x} stands
 * for a name or value. Those are translated too when they are in this list.
 */
export const details: Record<string, string> = {
  "{x} is required": "{x} gerekli",
  "{x} is too long": "{x} çok uzun",
  "{x} must be a date like 2026-01-31": "{x}, 2026-01-31 gibi bir tarih olmalı",
  "{x} must be someone with access to this project": "{x}, bu projeye erişimi olan biri olmalı",
  "{x} has a value that does not fit its type": "{x} alanındaki değer türüne uymuyor",
  "{x} has no range": "{x} alanında aralık aranamaz",
  "{x} is compared with a number": "{x} bir sayıyla karşılaştırılır",
  "{x} is true or false": "{x} evet ya da hayır olabilir",
  "{x} has no access to this project; the assignee was left empty":
    "{x} bu projeye erişemiyor; atanan boş bırakıldı",
  "{x} was not found among the people with access, so only the name was kept":
    "{x}, erişimi olanlar arasında bulunamadı; yalnızca adı saklandı",
  "Only someone who manages the workspace can import work in the name of others, so their names were kept as text":
    "Yalnızca workspace'i yöneten biri başkalarının adına içe aktarabilir; adları metin olarak saklandı",
  "The option {x} of {y} is not offered any more": "{y} alanının {x} seçeneği artık sunulmuyor",
  "The option {x} is listed twice": "{x} seçeneği iki kez yazılmış",
  "The default value uses the hidden option {x}":
    "Varsayılan değer, gizli {x} seçeneğini kullanıyor",
  "The text has no heading {x}": "Metinde {x} başlığı yok",
  "The text has the required heading {x} twice": "Zorunlu {x} başlığı metinde iki kez var",
  "Set the client ID and secret of {x} on the server first":
    "Önce sunucuda {x} için client ID ve secret ayarla",
  "Set KURA_OIDC_ISSUER and the client on the server first":
    "Önce sunucuda KURA_OIDC_ISSUER ve client ayarlarını yap",
  "This URL cannot be used: {x}": "Bu URL kullanılamaz: {x}",
  "The file cannot be read as CSV: {x}": "Dosya CSV olarak okunamıyor: {x}",
  "A field can have {x} options": "Bir alanda en fazla {x} seçenek olabilir",
  "A row can have {x} columns": "Bir satırda en fazla {x} sütun olabilir",
  "The file has more than {x} rows": "Dosyada {x} satırdan fazlası var",
  "A plan has 1 to {x} entries": "Bir plan 1 ile {x} arasında kayıt içerebilir",
  "Nothing was created.\n{x}": "Hiçbir şey oluşturulmadı.\n{x}",

  // After the name of a field, for a value of the wrong kind.
  "expected string": "metin olmalı",
  "expected number": "sayı olmalı",
  "invalid float": "sayı olmalı",
  "expected integer": "tam sayı olmalı",
  "invalid integer": "tam sayı olmalı",
  "expected boolean": "true ya da false olmalı",
  "invalid boolean": "true ya da false olmalı",
  "expected array": "liste olmalı",
  "expected object": "nesne olmalı",
  'expected value to be one of "{x}"': "şunlardan biri olmalı: {x}",
  "expected number >= {x}": "en az {x} olmalı",
  "expected number <= {x}": "en fazla {x} olmalı",
  "expected length >= {x}": "en az {x} karakter olmalı",
  "expected length <= {x}": "en fazla {x} karakter olmalı",
  "expected array length >= {x}": "en az {x} öğe içermeli",
  "expected array length <= {x}": "en fazla {x} öğe içermeli",
  "expected to be present": "gerekli",
  "unexpected property": "tanınmayan alan",
  "not valid": "geçerli değil",

  Title: "Başlık",
  Priority: "Öncelik",
  Estimate: "Tahmin",
  Name: "Ad",
  Note: "Not",
  Goal: "Hedef",
  Option: "Seçenek",
  Question: "Soru",
  Explanation: "Açıklama",
  Plan: "Plan",
  "What to change": "Nelerin değişeceği",
  "What the agent does": "Agent'ın yaptığı iş",
  "The name of the model": "Model adı",
  "Ready answer": "Hazır cevap",
  Description: "Açıklama",
  "Start date": "Başlangıç tarihi",
  "End date": "Bitiş tarihi",
  "Due date": "Bitiş tarihi",
  "Release date": "Yayın tarihi",
  "Field name": "Alan adı",
  "File name": "Dosya adı",
  "Label name": "Label adı",
  "Project name": "Proje adı",
  "Release name": "Release adı",
  "Sprint name": "Sprint adı",
  "Status name": "Durum adı",
  "Type name": "Tür adı",
  "Workspace name": "Workspace adı",

  "invalid URL": "URL geçerli değil",
  "URL must use https": "URL https ile başlamalı",
  "URL has no host": "URL'de sunucu adı yok",
  "URL must not contain credentials": "URL'de kullanıcı adı ya da parola olamaz",
  "URL must not contain a fragment": "URL'de # bölümü olamaz",
  "webhook address is not allowed": "Bu adrese izin verilmiyor",

  "Unknown {x}": "Tanınmayan değer: {x}",
  "Unknown category": "Tanınmayan kategori",
  "Unknown choice for standards": "Standartlar için tanınmayan seçim",
  "Unknown color": "Tanınmayan renk",
  "Unknown event kind {x}": "Tanınmayan olay türü: {x}",
  "Unknown field type": "Tanınmayan alan türü",
  "Unknown field {x}": "Tanınmayan alan: {x}",
  "Unknown first day of the week": "Haftanın ilk günü tanınmıyor",
  "Unknown kind of address": "Tanınmayan adres türü",
  "Unknown kind of link": "Tanınmayan bağlantı türü",
  "Unknown language": "Tanınmayan dil",
  "Unknown level": "Tanınmayan seviye",
  "Unknown release state": "Tanınmayan release durumu",
  "Unknown role": "Tanınmayan rol",
  "Unknown scope {x}": "Tanınmayan yetki: {x}",
  "Unknown state": "Tanınmayan durum",
  "Unknown time zone": "Tanınmayan saat dilimi",
  "Unknown view": "Tanınmayan görünüm",
  "Unknown visibility": "Tanınmayan görünürlük",
  "Unknown action": "Tanınmayan işlem",
  "Unknown order": "Tanınmayan sıralama",
  "Unknown sort order": "Tanınmayan sıralama",
  "Unknown priority": "Tanınmayan öncelik",
  "field_empty is true or false": "field_empty, true ya da false olabilir",

  "Choose both statuses": "İki durumu da seç",
  "The status is not in this project": "Durum bu projede yok",
  "You can pin at most 8 filters. Unpin another one first":
    "En fazla 8 filtre sabitleyebilirsin. Önce birini kaldır",
  "Ask for at most 100 keys at once": "Bir seferde en fazla 100 key sorulabilir",
  "The estimate must be a positive number": "Tahmin pozitif bir sayı olmalı",
  "The start date must not be after the due date": "Başlangıç, bitişten sonra olamaz",
  "The start date must not be after the end date": "Başlangıç, bitişten sonra olamaz",
  "Repeat must be a number and a unit, like 1d, 2w, 1m, 1y or 1w:mon,thu":
    "Tekrar, 1d, 2w, 1m, 1y ya da 1w:mon,thu gibi bir sayı ve birim olmalı",
  "The assignee does not have access to this project": "Atanan kişi bu projeye erişemiyor",
  "The sprint is not in this project": "Sprint bu projede yok",
  "The sprint is closed": "Sprint kapatılmış",
  "The parent is not in this project": "Üst issue bu projede yok",
  "The issue type is not in this project": "Issue türü bu projede yok",
  "An epic cannot have a parent": "Epic'in üst issue'su olamaz",
  "A subtask needs a parent": "Alt görevin bir üst issue'su olmalı",
  "An issue with children cannot become a subtask":
    "Alt issue'ları olan bir issue alt görev olamaz",
  "A subtask cannot be a parent": "Alt görev, üst issue olamaz",
  "An issue cannot be below itself": "Bir issue kendi altında olamaz",
  "Send either notes or notes_from with the value github":
    "Ya notes gönder ya da github değeriyle notes_from",
  "Send either label_ids or the labels to add and remove":
    "Ya label_ids ya da eklenecek ve çıkarılacak label'lar gönderilmeli",
  "A label is not in this workspace": "Bir label bu workspace'te yok",
  "A release is not in this project": "Bir release bu projede yok",
  "A custom field is not in this project": "Bir özel alan bu projede yok",
  "Only pull requests have a state": "Yalnızca pull request'lerin durumu olur",
  "The address must start with http:// or https://": "Adres http:// veya https:// ile başlamalı",
  "The text is too long": "Metin çok uzun",
  "The icon must be a name like circle-check": "Simge, circle-check gibi bir ad olmalı",
  "Give either an issue or a page": "Ya bir issue ya da bir sayfa belirtilmeli",
  "A sprint can be at most a year long": "Sprint en fazla bir yıl sürebilir",
  "A running sprint needs a start and an end date": "Süren sprint'in başlangıcı ve bitişi olmalı",
  "A sprint needs a start and an end date": "Sprint'in başlangıcı ve bitişi olmalı",
  "Open issues can only move to a planned sprint of this project":
    "Açık issue'lar yalnızca bu projenin planlanan bir sprint'ine taşınabilir",

  "Use a password with at least 10 characters": "En az 10 karakterli bir parola seç",
  "The password is too long": "Parola çok uzun",
  "Enter a valid email address": "Geçerli bir e-posta adresi gir",
  "Upload an image first": "Önce bir görsel yükle",
  "The key would already be expired": "API key'in süresi şimdiden dolmuş olurdu",
  "A key needs at least the read scope": "API key'in en az okuma yetkisi olmalı",

  "The format must be csv, json or markdown": "Biçim csv, json ya da markdown olmalı",
  "The file is not a complete Kura export": "Bu dosya eksiksiz bir Kura export'u değil",
  "This export was made by another version of Kura":
    "Bu export başka bir Kura sürümüyle oluşturulmuş",
  "The file has too many records": "Dosyada çok fazla kayıt var",
  "The file is not a ZIP file": "Bu dosya bir ZIP dosyası değil",
  "The ZIP can have 10,000 entries": "ZIP'te en fazla 10.000 dosya ve klasör olabilir",
  "The ZIP has no Markdown files that can be imported":
    "ZIP'te içe aktarılabilecek Markdown dosyası yok",
  "An import can have 5,000 pages": "Bir import'ta en fazla 5.000 sayfa olabilir",
  "The texts of all pages can have 16 MB together":
    "Tüm sayfaların metinleri birlikte en fazla 16 MB olabilir",
  "The texts can mention 20,000 different issues and pages":
    "Metinlerde en fazla 20.000 farklı issue ve sayfa geçebilir",
  "The files in the ZIP can have 1 GB together when unpacked":
    "ZIP'teki dosyalar açıldığında birlikte en fazla 1 GB olabilir",
  "The file lists something twice that must be unique":
    "Dosyada tek olması gereken bir şey iki kez var",
  "The file must be UTF-8 text": "Dosya UTF-8 metin olmalı",
  "The file is not a CSV file with a header row": "Dosya, başlık satırı olan bir CSV dosyası değil",
  "The header row needs a title column": "Başlık satırında title sütunu olmalı",

  "A standard can have at most 50 fields": "Bir standartta en fazla 50 alan olabilir",
  "The text can have at most 50 headings": "Metinde en fazla 50 başlık olabilir",
  "At most 50 sections can be sent": "En fazla 50 bölüm gönderilebilir",
  "A required heading needs a letter or digit": "Zorunlu başlıkta bir harf ya da rakam olmalı",

  "An agent has no email address and cannot be an administrator":
    "Agent'ın e-posta adresi yoktur ve agent yönetici olamaz",
  "The picture of someone else can only be removed": "Başkasının görseli yalnızca kaldırılabilir",
  "An agent has no password": "Agent'ın parolası yoktur",
  "An agent can be a member or a viewer": "Agent üye ya da izleyici olabilir",
  "It has the role of {x}": "Rolü {x} ile aynı",
  "This is the name of a program. Do that with its agent {x}":
    "Bu, bir programın adı. Bunu {x} adlı agent üzerinde yap",
  "Only the name of a program can be merged, not an agent":
    "Yalnızca bir programın adı birleştirilebilir, agent'ın kendisi değil",
  "Choose another name of the same agent": "Aynı agent'ın başka bir adını seç",
  "Registration is closed or open": "Kayıt ya açık ya kapalı olabilir",
  "Workspaces are created by everyone or by admins":
    "Workspace'leri ya herkes ya da yöneticiler oluşturur",

  "The URL is too long": "URL çok uzun",
  "Choose at least one event": "En az bir olay seç",
  "A webhook for an agent can only be about agent.assigned, agent.stopped, comment.created and mentioned":
    "Agent webhook'u yalnızca agent.assigned, agent.stopped, comment.created ve mentioned olaylarını bildirebilir",
  "A webhook needs a name and a URL": "Webhook'un adı ve URL'si olmalı",
  "There is no such workspace": "Böyle bir workspace yok",
  "Say which project": "Hangi proje olduğunu belirt",
  "There is no project {x}. Available: none": "{x} adlı bir proje yok. Mevcut: yok",
  "There is no project {x}. Available: {x}": "{x} adlı bir proje yok. Mevcut: {x}",
  "Several match the project {x}. Use an ID: {x}, {x}":
    "{x} projesine birden fazla sonuç uyuyor. Bir ID kullan: {x}, {x}",
  "The project is not in this workspace": "Proje bu workspace'te yok",
  "The agent is not in this workspace": "Agent bu workspace'te yok",

  "The filter is too large": "Filtre çok büyük",
  "Unknown kind {x}": "Tanınmayan tür: {x}",
  "Too many notifications at once": "Bir seferde çok fazla bildirim",
  "A reminder comes a minute to two years from now":
    "Hatırlatma, en erken bir dakika, en geç iki yıl sonrası için kurulabilir",
  "You have 200 reminders to come. Cancel some first":
    "Bekleyen 200 hatırlatman var. Önce birkaçını iptal et",
  "Time must be like 09:00": "Saat 09:00 gibi yazılmalı",
  "Reminders come 5 minutes to 30 days before":
    "Hatırlatma, bitişten 5 dakika ile 30 gün önce arasında gelebilir",

  "Only a published page of the same workspace that you can read can replace this one":
    "Bunun yerine yalnızca aynı workspace'te yayımlanmış ve okuyabildiğin bir sayfa geçebilir",
  "This page already replaces that one": "Bu sayfa zaten onun yerine geçiyor",
  "The template belongs to another wiki": "Şablon başka bir wiki'ye ait",
  "A page cannot move to another workspace": "Sayfa başka bir workspace'e taşınamaz",
  "A page cannot be moved below itself": "Sayfa kendi altına taşınamaz",

  "The address may contain only lowercase letters, digits and dashes":
    "Adreste yalnızca küçük harf, rakam ve tire olabilir",
  "Only members and viewers can be limited to projects":
    "Yalnızca üyeler ve izleyiciler projelerle sınırlanabilir",
  "Projects can be chosen only for limited members":
    "Proje yalnızca sınırlı üyeler için seçilebilir",
  "A project is not in this workspace": "Bir proje bu workspace'te yok",
  "Choose at least one project": "En az bir proje seç",

  "The comment is empty": "Yorum boş",
  "The comment to reply to does not exist": "Yanıtlanacak yorum artık yok",
  "Only the first comment of a thread can be resolved":
    "Yalnızca bir konunun ilk yorumu çözüldü olarak işaretlenebilir",
  "Use a PNG, JPEG, GIF, WebP or AVIF image": "PNG, JPEG, GIF, WebP ya da AVIF görseli kullan",
  "An issue cannot be linked to itself": "Issue kendisine bağlanamaz",
  "Both issues must be in the same workspace": "İki issue da aynı workspace'te olmalı",
  "The time must be between one second and 31 days": "Süre bir saniye ile 31 gün arasında olmalı",
  "The start time is not valid": "Başlangıç zamanı geçerli değil",
  "Give the time spent, or start a timer": "Harcanan süreyi gir ya da sayaç başlat",
  "Choose between 1 and 500 issues": "1 ile 500 arasında issue seç",
  "Give either a change or an action": "Ya bir değişiklik ya da bir işlem gönderilmeli",
  "The title, description, revision, page and handover note cannot be changed in bulk":
    "Başlık, açıklama, sürüm, sayfa ve devir notu toplu değiştirilemez",
  "Work starts today, {x}. The due date must not be before that":
    "İş bugün başlıyor: {x}. Bitiş tarihi bundan önce olamaz",
  "The issue is already in this project": "Issue zaten bu projede",
  "Both projects must be in the same workspace": "İki proje de aynı workspace'te olmalı",

  "The key must be 2 to 10 letters and digits and start with a letter":
    "Key 2-10 harf ve rakamdan oluşmalı ve harfle başlamalı",
  "The project is already in this workspace": "Proje zaten bu workspace'te",
  "The replacement must be another status of this project":
    "Yerine geçecek durum bu projenin başka bir durumu olmalı",
  "The replacement must be another type of the same level in this project":
    "Yerine geçecek tür bu projede aynı seviyede başka bir tür olmalı",
  "A transition uses a status that is not in this project":
    "Bir geçiş, bu projede olmayan bir durumu kullanıyor",
  "The same transition is listed twice": "Aynı geçiş iki kez yazılmış",
  "An issue that is done waits for nobody": "Biten bir issue kimseyi beklemez",
  "Add at least one option": "En az bir seçenek ekle",
  "Only select fields have options": "Yalnızca seçim alanlarının seçenekleri olur",
  "Only options of the field can be hidden": "Yalnızca alanın kendi seçenekleri gizlenebilir",
  "The type of a field cannot change. Create a new field":
    "Alanın türü değişmez. Yeni bir alan oluştur",
  "A key for every project cannot have a list of projects":
    "Bütün projelere açık bir API key'in proje listesi olamaz",
  "Choose the projects of the key": "API key'in projelerini seç",
  "Choose at least one project, or send limited: false for every project":
    "En az bir proje seç ya da bütün projeler için limited: false gönder",
  "Open issues can only move to another planned release of this project":
    "Açık issue'lar yalnızca bu projenin planlanan başka bir release'ine taşınabilir",
  "This is not the name of an organization at GitHub":
    "GitHub'da böyle bir organizasyon adı olamaz",
  "Opened, but the rules of the project do not allow {x} from {y}":
    "Açıldı, ama projenin kuralları {y} durumundan {x} durumuna geçişe izin vermiyor",
  "Merged, but the rules of the project do not allow {x} from {y}":
    "Merge edildi, ama projenin kuralları {y} durumundan {x} durumuna geçişe izin vermiyor",
  "Opened, but the issue could not go to {x}. {y}": "Açıldı, ama issue {x} durumuna geçemedi. {y}",
  "Say how it was checked": "Nasıl kontrol edildiği yazmıyor",
  "1 box is still open": "1 kutu hâlâ açık",
  "{x} boxes are still open": "{x} kutu hâlâ açık",
  "No merged code yet": "Henüz merge edilmiş kodu yok",
  "The build of {x} failed": "{x} için build başarısız oldu",
  "Somebody other than the agent has to finish it": "Agent'tan başka birinin bitirmesi gerekiyor",
  "Nobody took it yet. A person can finish it, or another agent after somebody took it":
    "Henüz kimse almadı. Bir kişi bitirebilir ya da biri aldıktan sonra başka bir agent",
  "Merged, but the issue could not go to {x}. {y}":
    "Merge edildi, ama issue {x} durumuna geçemedi. {y}",
  "The rules of the project do not allow {x} from {y}":
    "Projenin kuralları {y} durumundan {x} durumuna geçişe izin vermiyor",
  "The project has no status for finished work": "Projede bitmiş işler için bir durum yok",
  "The other issue is in the trash": "Diğer issue çöp kutusunda",
  "Name at most 100 labels": "En fazla 100 label seç",
  "state is none, open or all": "state yalnızca none, open ya da all olabilir",
  "state is waiting or declined": "state yalnızca waiting ya da declined olabilir",
  "The issue type is not in this project, or needs a parent":
    "Issue türü bu projede yok ya da bir üst issue gerektiriyor",
  "Only a duplicate can be closed with its link":
    "Yalnızca bir kopya, bağlantısıyla birlikte kapatılabilir",
  "GitHub does not show the issues of this repository. They may be switched off there":
    "GitHub bu repository'nin issue'larını göstermiyor. Orada kapatılmış olabilirler",
  "GitHub does not show the branch {x}": "GitHub {x} branch'ini göstermiyor",
  "The name of the branch is too long": "Branch adı çok uzun",
  "Only a repository that gives the releases can take over the past":
    "Geçmişi yalnızca release'leri veren repository alabilir",
  "The message cannot be read": "Mesaj okunamıyor",
  "At most 500 issues at once": "Bir seferde en fazla 500 issue",

  "Done can have 2000 characters": "Yapıldı bölümünde en fazla 2000 karakter olabilir",
  "Not done can have 2000 characters": "Yapılmadı bölümünde en fazla 2000 karakter olabilir",
  "Where can have 2000 characters": "Nerede bölümünde en fazla 2000 karakter olabilir",
  "What to watch can have 2000 characters": "Dikkat bölümünde en fazla 2000 karakter olabilir",
  "{x} can have 2000 characters": "{x} bölümünde en fazla 2000 karakter olabilir",
  "The handover note is empty": "Devir notu boş",
  "A question needs two to four ready answers":
    "Bir soruda iki ile dört arasında hazır cevap olmalı",
  "Two ready answers are the same": "Hazır cevaplardan ikisi aynı",
  "A plan has no explanation and no ready answers": "Planın açıklaması ve hazır cevapları olmaz",
  "Give a question or a plan, not both": "Ya bir soru ya da bir plan ver, ikisini birden değil",
  "The address of the session must start with https://": "Oturumun adresi https:// ile başlamalı",
  "The plan of a subtask is that of its parent": "Alt görevin planı, üst issue'nun planıdır",
  "Unknown choice for finished children": "Biten alt issue'lar için böyle bir seçenek yok",
  "Finished issues can be archived after 7, 14, 30 or 90 days, or 0 for never":
    "Biten issue'lar 7, 14, 30 ya da 90 gün sonra arşivlenebilir. 0, hiçbir zaman demek",
  "An agent can be quiet for 30, 60, 120 or 240 minutes, or 0 for ever":
    "Agent 30, 60, 120 ya da 240 dakika sonra sessiz sayılabilir. 0, hiçbir zaman demek",

  // Changes to a passage or a section of a text. Where in the text it is stays out of the Turkish.
  "Give only one of {x}, edits and section": "{x}, edits ve section'dan yalnızca biri gönderilmeli",
  "Give at most {x} edits": "En fazla {x} değişiklik gönderilebilir",
  "Give between 1 and 20 changes": "1 ile 20 arasında değişiklik gönderilmeli",
  "Give a number of days": "Bir gün sayısı gönderilmeli",
  "Edit {x} has no old passage. Nothing was changed":
    "{x}. değişiklikte eski metin yok. Hiçbir şey değiştirilmedi",
  "The old and the new passage of edit {x} are the same. Nothing was changed":
    "{x}. değişiklikte eski ve yeni metin aynı. Hiçbir şey değiştirilmedi",
  "The old passage of edit {x} is not in the text (0 matches). It must be the same to the letter, with marks and line breaks. {y}. Nothing was changed":
    "{x}. değişikliğin eski metni bulunamadı. İşaretler ve satır sonlarıyla birlikte harfi harfine aynı olmalı. Hiçbir şey değiştirilmedi",
  "The old passage of edit {x} has {n} matches, {y}. Take more of the text around the one you mean. Nothing was changed":
    "{x}. değişikliğin eski metni birden fazla yerde var. Hangisi olduğu anlaşılsın diye çevresinden daha fazla metin al. Hiçbir şey değiştirilmedi",
  "Edits {x} and {y} overlap. Put them together into one. Nothing was changed":
    "{x}. ve {y}. değişiklik üst üste biniyor. İkisini birleştir. Hiçbir şey değiştirilmedi",
  "Give the heading of the section": "Bölümün başlığını yaz",
  "No section has the heading {x} (0 matches). {y}": "{x} başlıklı bir bölüm yok",
  "{n} sections have the heading {x}: {y}. Name the one you mean by its address, such as #{z}":
    "{x} başlığı {n} bölümde var. Hangisini istediğini adresiyle yaz, örneğin #{z}",
  "The new text has the heading {x}, which would end the section {y}. Use smaller headings in it, or edits to add another section. Nothing was changed":
    "Yeni metindeki {x} başlığı {y} bölümünü bitirirdi. Daha küçük başlıklar kullan ya da yeni bir bölüm için edits kullan. Hiçbir şey değiştirilmedi",
  "The new text leaves a code block open or has HTML that would change what comes after the section. Nothing was changed":
    "Yeni metinde kapanmamış bir kod bloğu ya da bölümden sonrasını değiştirecek HTML var. Hiçbir şey değiştirilmedi",
  "The entries of a plan can have at most {n} blocked_by together":
    "Bir planın girdilerinde toplam en fazla {n} blocked_by olabilir",
  "Template name": "Şablonun adı",
  "A project can have {x} issue templates": "Bir projede en fazla {x} issue şablonu olabilir",
  "The texts of all issue templates of a project can have {x} bytes together. Shorten one or delete a template":
    "Bir projedeki tüm issue şablonlarının metinleri toplam en fazla {x} bayt olabilir. Birini kısalt ya da bir şablon sil",
  "The default template cannot have sub-issues. Choose another name":
    "Varsayılan şablonun alt issue'su olamaz. Başka bir ad seç",
  "The default template cannot have sub-issues": "Varsayılan şablonun alt issue'su olamaz",
  "A template can have {x} sub-issues": "Bir şablonda en fazla {x} alt issue olabilir",
  "The template has sub-issues, which a subtask cannot have. Choose another type":
    "Şablonun alt issue'ları var, alt görevin ise olamaz. Başka bir tür seç",
  "Sub-issue {n} of the template ({x}): {y}": "Şablonun {n}. alt issue'su ({x}): {y}",
  "The project has no issue template {x}": "Projede {x} adlı bir issue şablonu yok",
  "The session must be a SHA-256 in hex": "Oturum, hex olarak yazılmış bir SHA-256 olmalı",
  "Report at most {x} runs at once": "Tek seferde en fazla {x} çalışma bildirilebilir",
  "Report each run once": "Her çalışma bir kez bildirilir",
  "A run can have at most {x} models": "Bir çalışmada en fazla {x} model olabilir",
  "A number of tokens must be between 0 and 10,000,000,000":
    "Token sayısı 0 ile 10.000.000.000 arasında olmalı",
  "Give either task_id or page_id, not both": "task_id ya da page_id ver, ikisini birden değil",
  "Give task_id, page_id or workspace": "task_id, page_id ya da workspace ver",
  "size must be more than 0": "size 0'dan büyük olmalı",
  "The body must be exactly the size that prepare_upload was told":
    "İçerik, prepare_upload'a bildirilen boyutla tam olarak aynı olmalı",
  "The file did not arrive completely": "Dosya tam olarak ulaşmadı",
  "Not enough free disk space on the server to store this file":
    "Sunucuda bu dosyayı kaydetmek için yeterli boş disk alanı yok",
  "This download link is not valid any more": "Bu indirme linki artık geçerli değil",
  "Too many download links are open for this key. Wait for one to expire or use it":
    "Bu key için çok fazla açık indirme linki var. Birinin süresinin dolmasını bekle ya da kullan",
};
