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
  "Configure OpenID Connect first before turning it on":
    "Açmadan önce OpenID Connect ayarlarını yap",
  "Configure Google first before allowing domains":
    "Alan adlarına izin vermeden önce Google ayarlarını yap",
  "Enter valid domain names without http:// or @": "http:// veya @ olmadan geçerli alan adları gir",
  "At most 100 Google domains can be allowed": "En fazla 100 Google alan adına izin verilebilir",
  "Configure {x} first before turning it on": "Açmadan önce {x} ayarlarını yap",
  "{x} must not contain control characters": "{x} kontrol karakteri içeremez",
  "This address is not allowed": "Bu adrese izin verilmiyor",
  "The issuer must not contain a query or fragment": "Issuer içinde sorgu ya da # bölümü olamaz",
  "The OpenID Connect server calls itself {a}, not {b}":
    "OpenID Connect sunucusu kendini {b} değil, {a} olarak tanıtıyor",
  "Could not read the OpenID Connect discovery document: {x}":
    "OpenID Connect keşif belgesi okunamadı: {x}",
  "Issuer, name and trust_email apply only to OpenID Connect":
    "Issuer, ad ve trust_email yalnızca OpenID Connect için geçerli",
  "Enter the client secret again when changing the issuer or client ID":
    "Issuer ya da client ID'yi değiştirirken client secret'ı yeniden gir",
  "Enter the client secret again when changing the client ID":
    "Client ID'yi değiştirirken client secret'ı yeniden gir",
  "This provider is configured by environment variables on the server. Change or remove them there to edit it here":
    "Bu sağlayıcı sunucuda ortam değişkenleriyle ayarlandı. Burada düzenlemek için o değişkenleri değiştir ya da kaldır",
  "Client ID": "Client ID",
  "Client secret": "Client secret",
  Issuer: "Issuer",
  "Button name": "Düğme adı",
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
  "Hold reason": "Bekletme nedeni",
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
  "Select a runner agent": "Bir runner agent seç",
  "Unknown field {x}": "Tanınmayan alan: {x}",
  "Unknown field {x}. Use field:ID or field:NAME, or one of {y}":
    "Tanınmayan alan: {x}. field:ID ya da field:NAME veya şunlardan birini kullan: {y}",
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
  "order must be asc or desc": "Sıralama asc ya da desc olmalı",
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
  "The file is neither a ZIP nor a Markdown file": "Bu dosya ne ZIP ne de Markdown dosyası",
  "The file is too long for one page": "Dosya tek sayfa için çok uzun",
  "The file is not text in UTF-8": "Dosya UTF-8 metin değil",
  "The ZIP can have 10,000 entries": "ZIP'te en fazla 10.000 dosya ve klasör olabilir",
  "Too much of the ZIP cannot be imported. Leave out files that are too large, damaged or have no valid name, and try again":
    "ZIP'in çok büyük bir kısmı içe aktarılamıyor. Çok büyük, bozuk ya da adı geçersiz dosyaları çıkarıp yeniden dene",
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
  "Ready with no tag requested": "Tag istenmeden hazır",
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
  "Several match the agent {x}: {x}, {x}": "{x} agent'ına birden fazla sonuç uyuyor: {x}, {x}",

  "The filter is too large": "Filtre çok büyük",
  "Unknown filter key {a}. Valid: {b}": "Tanınmayan filtre anahtarı: {a}. Geçerli anahtarlar: {b}",
  "Use either {a} or {b}, not both": "{a} veya {b} anahtarından yalnızca birini kullan",
  "Put ! only on the first value of {a}": "! işaretini yalnızca {a} alanının ilk değerinde kullan",
  "{a} has an empty value": "{a} alanında boş bir değer var",
  "Say which project the sprint is in": "Sprint'in hangi projede olduğunu belirt",
  "Say which project the release is in": "Release'in hangi projede olduğunu belirt",
  "There is no parent task {a}": "Üst görev bulunamadı: {a}",
  "Several match the parent task {a}. Use an ID: {b}":
    "{a} üst görevine birden fazla sonuç uyuyor. Bir ID kullan: {b}",
  "There is no person {a}. Available: {b}": "{a} adlı bir kişi yok. Mevcut: {b}",
  "Several match the person {a}: {b}": "{a} kişisine birden fazla sonuç uyuyor: {b}",
  "There is no {a} {b}. Available: {c}": "{a}: {b} yok. Mevcut: {c}",
  "Several match the {a} {b}. Use an ID: {c}":
    "{a}: {b} için birden fazla eşleşme var. Bir ID kullan: {c}",
  "Unknown {a} {b}. Valid: {c}": "Tanınmayan {a}: {b}. Geçerli değerler: {c}",
  "{a} must be a time like 2026-01-31T14:00:00Z or positive Unix milliseconds":
    "{a}, 2026-01-31T14:00:00Z gibi bir zaman ya da pozitif Unix milisaniyesi olmalı",
  "ready is true or false": "ready, true ya da false olabilir",
  "Unknown kind {x}": "Tanınmayan tür: {x}",
  "Unknown kind {a}. Valid: {b}": "Tanınmayan tür: {a}. Geçerli değerler: {b}",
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
  "The title, description, file, revision, page and handover note cannot be changed in bulk":
    "Başlık, açıklama, dosya, sürüm, sayfa ve devir notu toplu değiştirilemez",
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
  "A question needs two to four ready answers, or a named person":
    "Bir soruda iki ile dört arasında hazır cevap olmalı ya da bir kişi belirtilmeli",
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
  "Give question_id or task_id, not both": "question_id ya da task_id ver, ikisini birden değil",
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

  // Runners, brain, team, reviews, skills, error sources and limits (2.1).
  "{x} must be between 1 and {y}": "{x}, 1 ile {y} arasında olmalı",
  "job_steps_days must be between 1 and 3650": "job_steps_days 1 ile 3650 arasında olmalı",
  "scope must be common or project": "scope, common ya da project olmalı",
  "action must be add, update, remove or core": "action, add, update, remove ya da core olmalı",
  "title and body are required to add a note": "Not eklemek için title ve body gerekli",
  "note_id and title or body are required to update a note":
    "Not güncellemek için note_id ile title ya da body gerekli",
  "The note is unchanged": "Not değişmedi",
  "note_id is required to remove a note": "Not silmek için note_id gerekli",
  "The core is unchanged": "Core değişmedi",
  "old_text matched more than once in the core": "old_text core içinde birden fazla yerde geçti",
  "new_text must not be empty": "new_text boş olamaz",
  "Provide body, new_text, or old_text with new_text for a core change":
    "Core değişikliği için body, new_text ya da old_text ile new_text gönderilmeli",
  "Provide title or body": "title ya da body gönderilmeli",
  "Brain text must not contain secrets, tokens or private keys":
    "Brain metninde secret, token ya da private key olamaz",
  "Total project environment variables cannot exceed 64 KB (65536 bytes)":
    "Projenin ortam değişkenleri toplam 64 KB (65536 bayt) sınırını aşamaz",
  "At most 100 build reports at once": "Tek seferde en fazla 100 build raporu gönderilebilir",
  "At most 100 task IDs allowed": "En fazla 100 task ID verilebilir",
  "Issue {x} does not belong to project {y}": "{x} issue'su {y} projesine ait değil",
  "Request body must be valid JSON": "İstek gövdesi geçerli bir JSON olmalı",
  "level must be error or warning": "level, error ya da warning olmalı",
  "max_per_hour must be between 1 and 100": "max_per_hour 1 ile 100 arasında olmalı",
  "The repository is not connected to this project": "Repository bu projeye bağlı değil",
  "Quiet hours time must be HH:MM": "Sessiz saatler HH:MM biçiminde olmalı",
  "Quiet hours days must be mon, tue, wed, thu, fri, sat or sun":
    "Sessiz saat günleri mon, tue, wed, thu, fri, sat ya da sun olmalı",
  "Select at least one day for quiet hours": "Sessiz saatler için en az bir gün seç",
  "Quiet hours require both from and to times":
    "Sessiz saatler için başlangıç ve bitiş saati birlikte gerekli",
  "Quiet hours from and to must differ": "Sessiz saatlerin başlangıcı ve bitişi farklı olmalı",
  "Program must be one of claude code, codex, antigravity or opencode":
    "Program claude code, codex, antigravity ya da opencode olmalı",
  "Select an active agent": "Etkin bir agent seç",
  "Parent node does not belong to this team": "Üstteki agent bu takımda değil",
  "agent_type must be runner or program": "agent_type, runner ya da program olmalı",
  "This agent cannot write in the project": "Bu agent bu projeye yazamaz",
  "A team node cannot report to itself": "Bir ekip düğümü kendisine bağlı olamaz",
  "Team tree cannot contain a cycle": "Ekip ağacında döngü olamaz",
  "Moving this node there would create a cycle": "Bu düğümü oraya taşımak döngü oluşturur",
  "Parent node does not belong to this project": "Üst düğüm bu projeye ait değil",
  "at_once must be between 1 and 8": "at_once 1 ile 8 arasında olmalı",
  "max_minutes must be between 1 and 1440": "max_minutes 1 ile 1440 arasında olmalı",
  "max_job_tokens must be between 0 and 1,000,000,000":
    "max_job_tokens 0 ile 1.000.000.000 arasında olmalı",
  "max_day_tokens must be between 0 and 1,000,000,000":
    "max_day_tokens 0 ile 1.000.000.000 arasında olmalı",
  "Pair a runner first or pass runner_id": "Önce bir runner eşleştir ya da runner_id gönder",
  "Issue template not found in this project": "Bu projede issue şablonu bulunamadı",
  "Recurrence must be 1 to 999 followed by d, w, m or y (weeks may add days like 1w:mon,thu)":
    "Tekrar 1-999 arası bir sayı ve ardından d, w, m ya da y olmalı (haftalıkta 1w:mon,thu gibi gün eklenebilir)",
  "A project can have at most 100 planned work entries":
    "Bir projede en fazla 100 planlı iş kaydı olabilir",
  "Agent not found": "Agent bulunamadı",
  "Server name must be 1 to 32 lowercase letters, digits, or hyphens":
    "Sunucu adı 1-32 küçük harf, rakam ya da tireden oluşmalı",
  "Server name cannot be kura": "Sunucu adı kura olamaz",
  "Invalid server URL": "Geçersiz sunucu URL'si",
  "Server URL must use https": "Sunucu URL'si https ile başlamalı",
  "Server key must not contain control characters": "Sunucu key'inde kontrol karakteri olamaz",
  "Built-in server name cannot be changed": "Yerleşik sunucunun adı değiştirilemez",
  "Built-in server URL cannot be changed": "Yerleşik sunucunun URL'si değiştirilemez",
  "Build time limit must be between 1 and 60 minutes": "Build süre sınırı 1 ile 60 dakika olmalı",
  "Build setup command must be at most 16 KB": "Build kurulum komutu en fazla 16 KB olabilir",
  "New issue limit per job must be between 0 and 50":
    "Job başına yeni issue sınırı 0 ile 50 arasında olmalı",
  "CI attempt limit must be between 0 and 20": "CI deneme sınırı 0 ile 20 arasında olmalı",
  "Monthly token limit must be between 0 and 10,000,000,000":
    "Aylık token sınırı 0 ile 10.000.000.000 arasında olmalı",
  "Review rounds must be between 1 and 10": "Review tur sayısı 1 ile 10 arasında olmalı",
  "Reviewer not found": "Reviewer bulunamadı",
  "Reviewer is disabled": "Reviewer devre dışı",
  "Reviewer must have write access to this project": "Reviewer'ın bu projeye yazma erişimi olmalı",
  "verdict must be ok or changes": "verdict, ok ya da changes olmalı",
  "At most 20 findings are allowed": "En fazla 20 bulgu eklenebilir",
  "At least one finding is required when requesting changes":
    "Değişiklik istendiğinde en az bir bulgu gerekli",
  "Provide wait_for_release or hold_reason to hold the merge":
    "Merge'i bekletmek için wait_for_release veya hold_reason verin",
  "Release not found in this project": "Release bu projede bulunamadı",
  "for must be read or push": "for, read ya da push olmalı",
  "repo must name the repository of the worktree": "repo, worktree'nin repository'sini belirtmeli",
  "head must be a commit SHA": "head bir commit SHA olmalı",
  "at most 100 commits may be listed": "En fazla 100 commit listelenebilir",
  "commits must contain commit SHAs": "commits yalnızca commit SHA içermeli",
  "Branch must match the branch of the job": "Branch, job'ın branch'iyle aynı olmalı",
  "Too many unpushed worktrees reported": "Çok fazla push edilmemiş worktree bildirildi",
  "unpushed_worktrees bytes must not be negative": "unpushed_worktrees bytes negatif olamaz",
  "unpushed_worktrees commits must not be negative": "unpushed_worktrees commits negatif olamaz",
  "This issue has more than one worktree; name the branch":
    "Bu issue'da birden fazla worktree var; branch adını belirt",
  "Confirmation must match the issue key and number of unpushed commits":
    "Onay metni issue key'i ve push edilmemiş commit sayısıyla eşleşmeli",
  "Maximum jobs must be between 1 and 32": "Maksimum job sayısı 1 ile 32 arasında olmalı",
  "Build places must be between 1 and 8": "Build yeri sayısı 1 ile 8 arasında olmalı",
  "Enter a valid git email address": "Geçerli bir git e-posta adresi gir",
  "Too many programs reported": "Çok fazla program bildirildi",
  "Too many running jobs reported": "Çok fazla çalışan job bildirildi",
  "Invalid running job reference": "Geçersiz çalışan job referansı",
  "Duplicate job in running list": "Çalışan listede tekrarlanan job var",
  "Too many held input IDs": "Çok fazla tutulan input ID bildirildi",
  "Invalid held input ID": "Geçersiz tutulan input ID",
  "disk_used_bytes must not be negative": "disk_used_bytes negatif olamaz",
  "disk_runner_bytes must not be negative": "disk_runner_bytes negatif olamaz",
  "programs_checked_at must not be negative": "programs_checked_at negatif olamaz",
  "disk_build_bytes must not be negative": "disk_build_bytes negatif olamaz",
  "disk_free_bytes must not be negative": "disk_free_bytes negatif olamaz",
  "disk_total_bytes must not be negative": "disk_total_bytes negatif olamaz",
  "memory_bytes must not be negative": "memory_bytes negatif olamaz",
  "Too many input IDs": "Çok fazla input ID",
  "At most 100 steps at once": "Tek seferde en fazla 100 adım gönderilebilir",
  "Step seq must not be negative": "Step seq negatif olamaz",
  "Only published wiki pages can be marked as skills":
    "Yalnızca yayımlanmış wiki sayfaları skill olarak işaretlenebilir",
  "Only published wiki pages can be approved as skills":
    "Yalnızca yayımlanmış wiki sayfaları skill olarak onaylanabilir",
  "Could not read screenshot bytes": "Screenshot verisi okunamadı",
  "Screenshot must be a valid PNG or JPEG image within size limits":
    "Screenshot, boyut sınırları içinde geçerli bir PNG veya JPEG olmalı",
  "Xyz must be between 0 and 1,000,000,000": "Xyz 0 ile 1.000.000.000 arasında olmalı",
  "decision must be approve, send_back or pass_on":
    "decision, approve, send_back ya da pass_on olmalı",
  "Fallback program must be one of claude code, codex, antigravity or opencode":
    "Fallback program, claude code, codex, antigravity ya da opencode olmalı",
  "Fallback program and model must differ from the primary program and model":
    "Fallback program ve model, birincil program ve modelden farklı olmalı",
  "head_sha must be a commit SHA": "head_sha bir commit SHA olmalı",
  "pushed_head_sha must be a commit SHA": "pushed_head_sha bir commit SHA olmalı",
  "head_oid must be a commit SHA": "head_oid bir commit SHA olmalı",
  "target_oid must be a commit SHA": "target_oid bir commit SHA olmalı",
  "At most 50 agents may be listed in works_for_agents":
    "works_for_agents içinde en fazla 50 agent listelenebilir",
  "An agent cannot list itself in works_for_agents":
    "Bir agent works_for_agents içinde kendini listeleyemez",
  "Select active agents only": "Yalnızca aktif agent'ları seç",
  "Duty must be auto, divides or works": "Duty, auto, divides ya da works olmalı",
  "At most 500 paths may be reported": "En fazla 500 path bildirilebilir",
  "At most 500 paths may be checked; pass folder prefixes or split the call":
    "En fazla 500 path kontrol edilebilir; klasör ön ekleri ver ya da çağrıyı böl",
  "At most 10 unpushed files may be listed": "Push edilmemiş en fazla 10 dosya listelenebilir",
  "unpushed_files_more must be between 0 and 10,000":
    "unpushed_files_more değeri 0 ile 10.000 arasında olmalı",
  "Author job ({x}) is still open on {y} for this pull request; wait for it, or stop it with stop_agent_job":
    "Author job ({x}), {y} üzerinde bu pull request için hâlâ açık; bekle ya da stop_agent_job ile durdur",
  "PR #{x} has commit {y} that was not pushed by Kura; review or revert it, or move the issue yourself to continue":
    "PR #{x}, Kura tarafından push edilmemiş {y} commit'ini içeriyor; devam etmek için incele, geri al ya da issue'yu kendin taşı",
  "Waiting: the runner needs Kura 2.2 or newer for this job, update it":
    "Bekliyor: runner bu job için Kura 2.2 veya üzeri gerektiriyor, güncelleyin",
  "Waiting for the runner to be updated to 2.7.1: run kura update there and restart it, or pull the new image of its container. Automatic updates take up to a day":
    "Runner'ın 2.7.1'e güncellenmesi bekleniyor: makinesinde kura update çalıştırıp yeniden başlatın ya da container'ının yeni image'ını çekin. Otomatik güncelleme en geç bir günde gelir",
  "This is not a push that Kura passes on: it takes the update of one branch, without shallow or signed push lines":
    "Kura bu push'u iletmiyor: yalnız tek bir branch güncellemesi alır, shallow ya da signed push satırı olmadan",
  "A push may change one branch only": "Bir push yalnız tek bir branch'i değiştirebilir",
  "The push did not arrive": "Push ulaşmadı",
  "Push options are not passed on": "Push option'ları iletilmez",
  "The agent may not change this pull request now": "Agent şu anda bu pull request'i değiştiremez",
  "A browser connection cannot use separate program names":
    "Tarayıcıdan kurulan bir bağlantı ayrı program adları kullanamaz",
  "Choose at least the read scope": "En az okuma iznini seçin",
  "A connection needs at least the read scope": "Bir bağlantının en az okuma izni olmalı",
  "Duplicate parameter Xyz": "Xyz parametresi birden fazla kez verilmiş",
  "The authorization request query is invalid": "Bağlantı isteği geçerli değil",
  "redirect_uri is not registered for this client": "redirect_uri bu program için kayıtlı değil",
  "response_type must be code": "response_type, code olmalı",
  "code_challenge_method must be S256": "code_challenge_method, S256 olmalı",
  "code_challenge must be a valid S256 challenge": "code_challenge geçerli bir S256 değeri olmalı",
  "The requested resource does not match this server": "İstenen resource bu server'a ait değil",
  "The named person cannot answer in this project": "Belirtilen kişi bu projede yanıt veremez",
  "Only a person can be named here, not an agent":
    "Burada bir agent değil, yalnızca bir kişi belirtilebilir",
  "The named person is disabled": "Belirtilen kişi devre dışı",
  "The named person can only read this project":
    "Belirtilen kişi bu projede yalnızca okuma yetkisine sahip",
  "The named agent is disabled": "Belirtilen agent devre dışı",
  "A runner agent cannot be named in ask_question. Use message_agent on the issue instead":
    "ask_question içinde bir runner agent belirtilemez. Bunun yerine issue üzerinde message_agent kullan",
  "The named agent has no owner to answer": "Belirtilen agent'ın yanıt verecek bir sahibi yok",
  "The owner of the named agent cannot answer in this project":
    "Belirtilen agent'ın sahibi bu projede yanıt veremez",
  "The owner of the named agent is disabled": "Belirtilen agent'ın sahibi devre dışı",
  "The owner of the named agent can only read this project":
    "Belirtilen agent'ın sahibi bu projede yalnızca okuma yetkisine sahip",
  "No active agent with this name or ID can be messaged in this project. Check list_workspace_members, or use ask_question with to for its owner":
    "Bu projede bu ad veya ID ile mesaj gönderilebilecek aktif bir agent yok. list_workspace_members ile kontrol et veya sahibi için to ile ask_question kullan",
  "No active agent with this name or ID can be messaged on this issue. Check team_status for team agents, or use ask_question with to for a person (runner jobs can only reply to connected agents that wrote to them here)":
    "Bu issue'da bu ad veya ID ile mesaj gönderilebilecek aktif bir agent yok. Takım agent'ları için team_status ile kontrol et veya bir kişi için to ile ask_question kullan (runner job'ları yalnızca burada kendilerine yazmış bağlı agent'lara yanıt verebilir)",
  "Cannot send a message to a connected agent on an outside issue. Use ask_question with to for its owner, or create_task_comment on the issue instead":
    "Dış kaynaklı bir issue'da bağlı bir agent'a mesaj gönderilemez. Bunun yerine sahibi için to ile ask_question veya issue'da create_task_comment kullan",
  "You are not allowed to message this agent on this issue (needs write access, a non-outside issue, and team or own_programs permission). Check team_status, or use ask_question with to for its owner":
    "Bu issue'da bu agent'a mesaj gönderme iznin yok (yazma yetkisi, dış kaynaklı olmayan bir issue ve takım veya own_programs izni gerekir). team_status ile kontrol et veya sahibi için to ile ask_question kullan",
  "Enter a repository address such as owner/name or a URL":
    "owner/name veya bir URL gibi geçerli bir repository adresi gir",
  "The repository address is too long": "Repository adresi çok uzun",
  "At most 50 repository addresses per project":
    "Proje başına en fazla 50 repository adresi olabilir",
  "This repository address is already listed for this project":
    "Bu repository adresi bu projede zaten ekli",
  "to_user_id can only be used when passing on to a person":
    "to_user_id yalnızca bir kişiye aktarırken kullanılabilir",
  "to_user_id can only be used when passing on a plan":
    "to_user_id yalnızca bir plan aktarılırken kullanılabilir",
  "Give to_user_id or to_user_ids, not both":
    "to_user_id veya to_user_ids verin, ikisini birden değil",
  "A question can have at most 10 receivers": "Bir soruda en fazla 10 alıcı olabilir",
  "Receiver ID cannot be empty": "Alıcı ID'si boş olamaz",
  "A plan can only have one receiver": "Bir planın yalnızca bir alıcısı olabilir",
  "A question with several receivers cannot be passed on. Answer it, or ask the new person":
    "Birden fazla alıcısı olan bir soru aktarılamaz. Yanıtlayın veya yeni kişiye sorun",
  "wait_for must be one or all": "wait_for one ya da all olmalı",
  "A plan can only wait for one receiver": "Bir plan yalnızca bir alıcıyı bekleyebilir",
  "You have already answered this question. Use note to add news":
    "Bu soruyu zaten yanıtladın. Ek bilgi için note kullan",
  "Waiting for {x}. Write a comment on the issue instead":
    "{x} bekleniyor. Bunun yerine issue'ya yorum yaz",
  "Waiting for {x}. Use note to add news instead":
    "{x} bekleniyor. Bunun yerine ek bilgi için note kullan",
  "No receiver is left to answer. Withdraw the question or write a comment on the issue instead":
    "Yanıtlayacak alıcı kalmadı. Soruyu geri çek ya da bunun yerine issue'ya yorum yaz",
  "No receiver is left to answer. Withdraw the question instead":
    "Yanıtlayacak alıcı kalmadı. Bunun yerine soruyu geri çek",
  "{x}: The named person cannot answer in this project":
    "{x}: Belirtilen kişi bu projede yanıt veremez",
  "{x}: The named person is disabled": "{x}: Belirtilen kişi devre dışı",
  "{x}: The named person can only read this project":
    "{x}: Belirtilen kişi bu projede yalnızca okuma yetkisine sahip",
  "{x}: The named agent is disabled": "{x}: Belirtilen agent devre dışı",
  "{x}: A runner agent cannot be named in ask_question. Use message_agent on the issue instead":
    "{x}: ask_question içinde bir runner agent belirtilemez. Bunun yerine issue üzerinde message_agent kullanın",
  "{x}: The named agent has no owner to answer":
    "{x}: Belirtilen agent'ın yanıt verecek bir sahibi yok",
  "{x}: The owner of the named agent cannot answer in this project":
    "{x}: Belirtilen agent'ın sahibi bu projede yanıt veremez",
  "{x}: The owner of the named agent is disabled": "{x}: Belirtilen agent'ın sahibi devre dışı",
  "{x}: The owner of the named agent can only read this project":
    "{x}: Belirtilen agent'ın sahibi bu projede yalnızca okuma yetkisine sahip",
  "A plan must belong to an issue": "Bir plan bir issue'ya ait olmalı",
  "Name the person to ask when there is no issue": "Issue olmadığında sorulacak kişiyi belirtin",
  "Plans cannot be asked back. Approve or send back instead":
    "Planlar geri sorulamaz. Bunun yerine onaylayın veya geri gönderin",
  "Cannot ask back and pass on at the same time":
    "Geri sorma ve bir kişiye aktarma aynı anda yapılamaz",
  "user_id and item are required": "user_id ve item gerekli",
  "Branch cannot be empty or the default branch": "Branch boş ya da default branch olamaz",
  "wait_seconds must be between 0 and 25": "wait_seconds 0 ile 25 arasında olmalı",
  "Invalid before cursor": "Geçersiz before cursor değeri",
  "claim requires task_id, not question_id": "claim, question_id ile değil task_id ile kullanılır",
  "tab must be you, others, finished or all (admins of the workspace only)":
    "tab, you, others, finished ya da all (yalnızca workspace yöneticileri için) olmalı",
  "Only admins of the workspace see the conversations of everybody. Your own are in the tabs you, others and finished":
    "Herkesin konuşmalarını yalnızca workspace yöneticileri görür. Seninkiler you, others ve finished sekmelerinde",
  "auto_update_mode must be off, minor or major": "auto_update_mode, off, minor ya da major olmalı",
  "auto_update_wait_hours must be between 0 and 720":
    "auto_update_wait_hours 0 ile 720 arasında olmalı",
  "version must be a release version like 2.4.2": "version, 2.4.2 gibi bir release sürümü olmalı",
  "No release version is running": "Çalışan bir release sürümü yok",
  "No update version is available": "Kurulabilecek bir güncelleme sürümü yok",
  "Cannot install a version older than or equal to the running one":
    "Çalışan sürüme eşit veya daha eski bir sürüm kurulamaz",
  "layout must be auto, blue-green or single": "layout, auto, blue-green ya da single olmalı",
  "state must be started, installed, rolled-back or failed":
    "state, started, installed, rolled-back ya da failed olmalı",
  "The HTML file must be text in UTF-8": "HTML dosyası UTF-8 metin olmalı",
  "The HTML page is too large (max 2 MB)": "HTML sayfası çok büyük (en fazla 2 MB)",
  "The text file must be text in UTF-8": "Metin dosyası UTF-8 metin olmalı",
  "The text file is too large (max 500,000 bytes)":
    "Metin dosyası çok büyük (en fazla 500.000 bayt)",
  "Unknown kind of page": "Tanınmayan sayfa türü",
  "file_id is only for HTML pages": "file_id yalnızca HTML sayfaları içindir",
  "file_id must refer to a .md, .markdown or .txt file":
    "file_id bir .md, .markdown veya .txt dosyası olmalı",
  "file_id is not supported in a plan": "file_id bir planda desteklenmiyor",
  "Give either body or file_id, not both": "body veya file_id verin, ikisini birden değil",
  "Give either description or file_id, not both":
    "description veya file_id verin, ikisini birden değil",
  "HTML pages cannot use a template": "HTML sayfalarında şablon kullanılamaz",
  "HTML pages cannot be marked as skills": "HTML sayfaları skill olarak işaretlenemez",
  "Use body or file_id to replace an HTML page":
    "Bir HTML sayfasını değiştirmek için body veya file_id kullan",
  "Unknown release setting": "Tanınmayan release ayarı",
  "Release wait time must be between 0 and 1440 minutes":
    "Tag bekleme süresi 0 ile 1440 dakika arasında olmalı",
  "This project lets only a person bring out releases. A manager can change the setting under Project settings or tag it on GitHub":
    "Bu projede release'leri yalnızca bir kişi çıkarır. Proje yöneticisi ayarı değiştirebilir veya tag'i GitHub'da koyabilir",
  "Only the top agent of the project team in a running job or a project manager may request a release tag":
    "Yalnızca çalışan bir job'daki proje ekibinin üst agent'ı veya bir proje yöneticisi release tag'i isteyebilir",
  "Only the top agent of the project team may request a release tag":
    "Yalnızca proje ekibinin üst agent'ı release tag'i isteyebilir",
  "The owner of the top agent must manage this project to bring out releases":
    "Release çıkarmak için üst agent'ın sahibinin bu projeyi yönetme yetkisi olmalı",
  "There is no announced release tag to stop": "Durdurulacak duyurulmuş bir release tag'i yok",
  "There is no announced release tag to send out now":
    "Şimdi gönderilecek duyurulmuş bir release tag'i yok",
  "A release tag is already announced or in progress. Stop it first or wait for it to finish":
    "Bir release tag'i zaten duyurulmuş veya oluşturuluyor. Önce durdur ya da bitmesini bekle",
  "Only a planned release can be tagged": "Yalnızca planlı bir release tag'lenebilir",
  "The release has no issues. Add at least one finished issue with save_release":
    "Release'te issue yok. save_release ile en az bir bitmiş issue ekle",
  "Pre-releases and build metadata are not supported. Use a plain version such as v1.4.0 or 1.4.0":
    "Pre-release ve build metadata desteklenmiyor. v1.4.0 veya 1.4.0 gibi sade bir sürüm kullan",
  "Release name must be a version such as v1.4.0 or 1.4.0. Rename it with save_release":
    "Release adı v1.4.0 veya 1.4.0 gibi bir sürüm olmalı. save_release ile yeniden adlandır",
  "Release name must be a plain version such as v1.4.0 or 1.4.0. Rename it with save_release":
    "Release adı v1.4.0 veya 1.4.0 gibi sade bir sürüm olmalı. save_release ile yeniden adlandır",
  "No GitHub repository is connected to this project. Connect one in project settings first":
    "Bu projeye bağlı bir GitHub repository'si yok. Önce proje ayarlarından bağla",
  "Repository {x} is not connected to this project. Connected: {y}":
    "{x} repository'si bu projeye bağlı değil. Bağlı olanlar: {y}",
  "A connected GitHub App is required to create release tags":
    "Release tag'i oluşturmak için bağlı bir GitHub App gerekli",
  "The GitHub App installation is suspended": "GitHub App kurulumu askıya alınmış",
  "CI status could not be verified on GitHub": "CI durumu GitHub'da doğrulanamadı",
  "The release no longer exists": "Release artık yok",
  "Path is required": "Yol gerekli",
  "The path is too long": "Yol çok uzun",
  "Use a path of this Kura": "Bu Kura'ya ait bir yol kullan",
  "kind must be missing or broken": "kind, missing ya da broken olmalı",
  "The receiving project was deleted": "Raporların gideceği proje silindi",
  "The receiving project is archived": "Raporların gideceği proje arşivlendi",
  "The person who chose the receiving project left or was disabled":
    "Raporların gideceği projeyi seçen kişi ayrıldı ya da devre dışı bırakıldı",
  "The person who chose the receiving project no longer has write access to it":
    "Raporların gideceği projeyi seçen kişinin artık yazma yetkisi yok",
  "kind must be declined or exists": "kind, declined ya da exists olmalı",
  "Report number must be positive": "Rapor numarası pozitif olmalı",
  "Start time cannot be negative": "Başlangıç zamanı negatif olamaz",
  "End time cannot be negative": "Bitiş zamanı negatif olamaz",
  "Start time must be before end time": "Başlangıç zamanı bitiş zamanından önce olmalı",
  "Choose a period of at most 366 days": "En fazla 366 günlük bir dönem seçin",
  "Review limit reached ({x}/{y} reviews requesting changes); a manager can raise review rounds in project settings, or a person can reassign the issue or retry a waiting, failed, stopped, or canceled job":
    "Review sınırına ulaşıldı ({x}/{y} değişiklik isteyen review); bir yönetici proje ayarlarında review turunu artırabilir ya da bir kişi issue'yu yeniden atayabilir veya bekleyen, fail olan, durdurulmuş ya da iptal edilmiş bir job'ı yeniden deneyebilir",
  "No next event: {x}": "Sonraki olay yok: {x}",
  "attempt must be positive": "attempt pozitif olmalı",
  "run_id must be positive": "run_id pozitif olmalı",
  "job_id must be positive": "job_id pozitif olmalı",
  "pull_request must be positive": "pull_request pozitif olmalı",
  "Give either tag or run_id, not both": "tag ya da run_id ver, ikisini birden değil",
  "Give exactly one of pull_request, commit, or run_id":
    "pull_request, commit ya da run_id değerlerinden tam olarak birini ver",
  "commit must be a 7-40 character hex SHA": "commit 7-40 karakterlik onaltılık SHA olmalı",
  "repo is not valid": "repo geçerli değil",
  "tag is not valid": "tag geçerli değil",
  "workflow is not valid": "workflow geçerli değil",
  "artifact name is not valid": "artifact adı geçerli değil",
  "artifact name is required": "artifact adı gerekli",
  "Whoever it acted for is gone. Somebody else can switch it on and lend it their rights":
    "Adına çalıştığı kişi artık yok. Başka biri açarsa onun yetkileriyle çalışır",
  "The API key with which it was written is not valid any more":
    "Yazıldığı API key artık geçerli değil",
  "The account of whoever it acted for is disabled": "Adına çalıştığı hesap kapatılmış",
  "Whoever it acts for may not write in the project any more":
    "Adına çalıştığı kişinin ya da agent'ın projede yazma yetkisi kalmamış",
  "Its schedule has no next day": "Zamanlamasında sonraki bir gün yok",
  "Its condition does not work any more: {x}": "Koşulu artık çalışmıyor: {x}",
  "It ran more than {n} times within an hour. Look whether it starts itself, or raise max_per_hour":
    "Bir saat içinde {n} defadan fazla çalıştı. Kendini başlatıp başlatmadığına bak ya da sınırı yükselt",
  "It ran more than {n} times within an hour. Look whether it starts itself, or raise the hourly limit":
    "Bir saat içinde {n} defadan fazla çalıştı. Kendini başlatıp başlatmadığına bak ya da sınırı yükselt",
  "{n} runs in a row failed, the last one with: {x}":
    "Üst üste {n} çalışma başarısız oldu (son: {x})",
  "{n} runs in a row failed (last: {x})": "Üst üste {n} çalışma başarısız oldu (son: {x})",
  "The owner of the agent has paused it": "Agent'ı sahibi duraklatmış",
  "The rule was switched off before it began": "Çalışma başlamadan otomasyon kapatıldı",
  "The automation was switched off before it began": "Çalışma başlamadan otomasyon kapatıldı",
  "The issue does not match the condition": "Issue koşula uymuyor",
  "The issue is not overdue any more": "Issue artık gecikmiş değil",
  "The trigger of the rule was changed before it began":
    "Başlamadan önce otomasyonun tetikleyicisi değişti",
  "The trigger of the automation was changed before it began":
    "Başlamadan önce otomasyonun tetikleyicisi değişti",
  "Rules and the agents they start followed each other {n} times. The chain ends here":
    "Otomasyonlar ve başlattıkları agent'lar {n} kez birbirini izledi. Zincir burada bitiyor",
  "Automations and the agents they start followed each other {n} times. The chain ends here":
    "Otomasyonlar ve başlattıkları agent'lar {n} kez birbirini izledi. Zincir burada bitiyor",
  "Kura had a problem of its own": "Kura'nın kendi içinde bir sorun oldu",
  "Action {n}: {x}": "{n}. işlem: {x}",
  "The rule started an agent {n} times within a day, which is the most":
    "Otomasyon bir günde {n} kez agent başlattı, en fazla bu kadar olabilir",
  "The automation started an agent {n} times within a day, which is the most":
    "Otomasyon bir günde {n} kez agent başlattı, en fazla bu kadar olabilir",
  "Nothing to change": "Değişecek bir şey yok",
  Changed: "Değiştirildi",
  Commented: "Yorum yazıldı",
  "Created {x}. {y}": "{x} oluşturuldu. {y}",
  "Created {x}": "{x} oluşturuldu",
  "Linked already": "Zaten bağlı",
  Linked: "Bağlandı",
  "Nobody to tell": "Bildirim gönderilecek kimse yok",
  "Nobody to notify": "Bildirim gönderilecek kimse yok",
  "Told {n}": "{n} kişiye bildirildi",
  "Notified {n}": "{n} kişiye bildirildi",
  "The agent starts": "Agent başlıyor",
  "The agent waits for the approval of its owner": "Agent, sahibinin onayını bekliyor",
  "The agent is paused by its owner": "Agent'ı sahibi duraklatmış",
  "The agent was woken too often here and does not start":
    "Agent bu issue'da çok sık uyandırıldı, başlamıyor",
  "The agent has it, but has no runner that starts it":
    "Issue agent'ta, ama onu başlatacak bir runner yok",
  "The issue is finished, so no agent starts": "Issue bitmiş, agent başlamıyor",
  "No agent has the issue": "Issue bir agent'ta değil",
  "Somebody stopped the agent on this issue, or has yet to approve it":
    "Agent bu issue'da durdurulmuş ya da hâlâ onay bekliyor",
  "The agent is at work on it already": "Agent zaten üzerinde çalışıyor",
  "This is what the schedule would find now": "Zamanlamanın şu an bulacağı issue'lar bunlar",
  "These became overdue in the last days and are open now":
    "Son günlerde tarihi geçen ve hâlâ açık olanlar bunlar",
  "The history does not keep when checks of a pull request became red, so this cannot be counted. The rule itself is fine":
    "Bir pull request'in check'lerinin ne zaman kırmızı olduğu geçmişte tutulmuyor, bu yüzden sayılamıyor. Otomasyonun kendisinde sorun yok",
  "The history does not keep when checks of a pull request became red, so this cannot be counted. The automation itself is fine":
    "Bir pull request'in check'lerinin ne zaman kırmızı olduğu geçmişte tutulmuyor, bu yüzden sayılamıyor. Otomasyonun kendisinde sorun yok",
  "A project can have at most {n} automations. Change or delete one that is off":
    "Bir projede en fazla {n} otomasyon olabilir. Kapalı olanlardan birini değiştir ya da sil",
  "A rule has 1 to {n} actions": "Bir otomasyonda 1 ile {n} arasında işlem olur",
  "An automation has 1 to {n} actions": "Bir otomasyonda 1 ile {n} arasında işlem olur",
  "max_per_hour is 1 to {n}": "Saatlik sınır 1 ile {n} arasında olmalı",
  "{x} is no {y} of this project": "{x}, bu projede bir {y} değil",
  "The condition is too long": "Koşul çok uzun",
  "A rule starts at most one agent": "Bir otomasyon en fazla bir agent başlatır",
  "An automation starts at most one agent": "Bir otomasyon en fazla bir agent başlatır",
  "every is a number and d, w, m or y, such as 1d, 2w or 1w:mon,thu":
    "Tekrar, bir sayı ile d, w, m ya da y olmalı; örneğin 1d, 2w ya da 1w:mon,thu",
  "There is no issue to act on: a schedule needs a condition that finds some, and a release has none. Use create_issue or notify":
    "Üzerinde çalışılacak issue yok: zamanlama için bir koşul gerekir, release'in ise issue'su yoktur. Issue oluştur ya da bildir",
  "A release has no issue to which a condition could apply":
    "Release'in koşul uygulanacak bir issue'su yok",
  "A pull request has no issue to which a condition could apply":
    "Pull request'in koşul uygulanacak bir issue'su yok",
  "There is no issue whose {{key}} or {{title}} could be filled in":
    "{{key}} ya da {{title}} yerine yazılacak bir issue yok",
  "{{title}} works in the title only. {{key}} shows the issue in a text":
    "{{title}} yalnızca başlıkta çalışır. Metinde issue'yu {{key}} gösterir",
  "set needs something to set": "Değiştirilecek en az bir alan seç",
  "comment needs text": "Yorum için metin gerekli",
  "create_issue needs a title": "Yeni issue için başlık gerekli",
  "link needs issue_id": "Bağlantı için issue_id gerekli",
  "notify needs text and to": "Bildirim için mesaj ve en az bir alıcı gerekli",
  "start_agent needs agent_id: an agent of the project, or assignee": "Başlatılacak agent'ı seç",
  "Use start_agent to give the issue to an agent":
    "Issue'yu bir agent'a vermek için agent başlatma işlemini kullan",
  "A rule links issues of its own project only":
    "Otomasyon yalnızca kendi projesindeki issue'ları bağlar",
  "An automation links issues of its own project only":
    "Otomasyon yalnızca kendi projesindeki issue'ları bağlar",
  "due_in_days is 0 to 3650": "Bitiş için gün sayısı 0 ile 3650 arasında olmalı",
  "A trial needs the ID of a rule, or trigger and actions":
    "Deneme için kayıtlı bir otomasyon ya da olay ile işlemler gerekli",
  "A trial needs the ID of an automation, or trigger and actions":
    "Deneme için kayıtlı bir otomasyon ya da olay ile işlemler gerekli",
  "A rule needs name, trigger and actions": "Otomasyon için ad, olay ve işlemler gerekli",
  "An automation needs name, trigger and actions": "Otomasyon için ad, olay ve işlemler gerekli",
  "{x} is no {y} of this project. There are: {z}": "{x}, bu projede bir {y} değil. Olanlar: {z}",
  "Several have the name {x}. Give the ID of the {y}":
    "{x} adında birden fazla var. {y} için ID ver",
  "by is people or agents": "by, people ya da agents olmalı",
  "by is for changes of issues and comments only":
    "Kimin değiştirdiği yalnızca issue değişiklikleri ve yorumlar için seçilebilir",
  "author is for pull.opened only": "author yalnızca pull.opened için kullanılır",
  "author must be a GitHub login or name[bot]":
    "author bir GitHub kullanıcı adı ya da ad[bot] olmalı",
  "field, from and to are for issue.changed only":
    "field, from ve to yalnızca issue.changed için kullanılır",
  "every, time and date are for schedule only":
    "every, time ve date yalnızca schedule için kullanılır",
  "from and to need a field": "Eski ve yeni değer için bir alan seç",
  "from and to have at most {n} values": "Eski ve yeni değerde en fazla {n} değer olabilir",
  "The history does not compare values of {x}": "{x} alanının değerleri geçmişte karşılaştırılmaz",
  "time must be like 09:00": "Saat 09:00 gibi olmalı",
  "The condition does not know {x}. It takes the names of the issue list, such as status_id, category, type_id, priority, label_id, assignee_id or q":
    "Koşul {x} adını tanımıyor. Issue listesindeki adlar kullanılır; örneğin status_id, category, type_id, priority, label_id, assignee_id ya da q",
  "kind is blocks, blocked_by, relates, duplicates or duplicated_by":
    "kind; blocks, blocked_by, relates, duplicates ya da duplicated_by olmalı",
  "notify reaches at most {n}": "En fazla {n} kişiye bildirilebilir",
  "{x} is no agent": "{x} bir agent değil",
  "every has no next day": "Tekrarın sonraki bir günü yok",
  "The project is archived": "Proje arşivlenmiş",
  "Not found, or you do not have access to it": "Bulunamadı ya da erişim yetkin yok",
  "You are not allowed to start this agent": "Bu agent'ı başlatma yetkin yok",
  "You do not have permission to do this": "Bunu yapmak için yetkin yok",
  "The title": "Başlık",
  "The description": "Açıklama",
  "The text": "Metin",
  status: "durum",
  type: "tür",
  sprint: "sprint",
  release: "release",
  label: "label",
  "custom field": "özel alan",
  "person or agent": "kişi veya agent",
  "Unknown trigger {x}. Use one of {y}":
    "Tanınmayan tetikleyici: {x}. Şunlardan birini kullan: {y}",
  "Unknown field {x}. Use field:ID or one of {y}":
    "Tanınmayan alan: {x}. field:ID ya da şunlardan birini kullan: {y}",
  "Unknown action {x}. Use one of {y}": "Tanınmayan işlem: {x}. Şunlardan birini kullan: {y}",
  "Unknown priority {x}": "Tanınmayan öncelik: {x}",
  "Unknown run state {x}": "Tanınmayan çalışma durumu: {x}",
  "Missing sections: {x}": "Eksik bölümler: {x}",
  "Missing fields: {x}": "Eksik alanlar: {x}",
  "Fill in what is missing on the issue": "Eksik olanları issue'da doldur",
  "Give due_date in the same call: today plus an honest estimate":
    "Aynı çağrıda bitiş tarihi ver: bugün artı gerçekçi bir tahmin",
  "Give start_date in the same call: the day the work began":
    "Aynı çağrıda başlangıç tarihi ver: işin başladığı gün",
  "Give due_date in the same call: the day it was due, or today":
    "Aynı çağrıda bitiş tarihi ver: bitmesi gereken gün ya da bugün",
  "Give start_date and due_date in the same call: the day the work began, the day it was due, or today":
    "Aynı çağrıda başlangıç tarihi ve bitiş tarihi ver: işin başladığı gün, bitmesi gereken gün ya da bugün",
  "Hold until time is required": "Bekletme bitiş zamanı gerekli",
  "Hold until must be an RFC 3339 timestamp": "Bekletme bitiş zamanı RFC 3339 biçiminde olmalı",
  "Hold until must be in the future": "Bekletme bitiş zamanı gelecekte olmalı",
  "Hold until can be at most 14 days ahead": "Bekletme bitiş zamanı en fazla 14 gün ileri olabilir",
  "Import source": "İçe aktarma kaynağı",
  "Import address": "İçe aktarma adresi",
  "Import account": "İçe aktarma hesabı",
  "Import token": "İçe aktarma token'ı",
  "Source key": "Kaynak anahtarı",
  "Source name": "Kaynak adı",
  "Target key": "Hedef anahtar",
  "Unknown import source": "Tanınmayan içe aktarma kaynağı",
  "Import address must use http or https": "İçe aktarma adresi http veya https kullanmalı",
  "Import address must have a host": "İçe aktarma adresinde sunucu adı olmalı",
  "Import address must not contain a user name or password":
    "İçe aktarma adresi kullanıcı adı ya da parola içermemeli",
  "Import address must not contain a fragment": "İçe aktarma adresi # bölümü içermemeli",
  "Unknown import mode": "Tanınmayan içe aktarma modu",
  "Mapping is too large": "Eşleştirme çok büyük",
  "Mapping must be a JSON object": "Eşleştirme bir JSON nesnesi olmalı",
  "Address is not allowed; list exact host:port values in KURA_IMPORT_PRIVATE_HOSTS to allow a private Jira host (cloud metadata addresses stay refused)":
    "Bu adrese izin verilmiyor; özel bir Jira sunucusuna izin vermek için KURA_IMPORT_PRIVATE_HOSTS ayarına tam host:port değerlerini yaz (bulut metadata adresleri her zaman engellenir)",
  "Jira Cloud requires an email address and API token":
    "Jira Cloud için e-posta adresi ve API token gerekli",
  "Self-hosted Jira uses a personal access token, not an email and password":
    "Kendi barındırılan Jira e-posta ve parola değil, kişisel erişim tokenı kullanır",
  "Jira refused the credentials. Check the email address and token, then try again":
    "Jira kimlik bilgilerini reddetti. E-posta adresini ve tokenı kontrol edip yeniden dene",
  "Jira returned a redirect, which is not followed. Enter the final Jira address":
    "Jira bir yönlendirme döndürdü; yönlendirmeler izlenmez. Nihai Jira adresini gir",
  "The key must be 2 to 10 letters and digits and start with a letter. Choose a different target_key, such as {x}":
    "Anahtar harfle başlayan 2 ile 10 harf ve rakamdan oluşmalı. {x} gibi başka bir target_key seç",
  "Unknown Jira issue type {x}. Use one of the type IDs returned by the dry run":
    "Bilinmeyen Jira issue türü {x}. Ön kontrolde dönen tür ID'lerinden birini kullan",
  "Unknown issue type level {x}. Valid: epic, standard, subtask":
    "Bilinmeyen issue türü seviyesi {x}. Geçerli değerler: epic, standard, subtask",
  'A project needs at least one standard issue type. Set at least one type in types to "standard"':
    'Bir projede en az bir standart issue türü gerekir. types içinde en az bir türü "standard" yap',
  "Unknown Jira status {x}. Use one of the status IDs returned by the dry run":
    "Bilinmeyen Jira durumu {x}. Ön kontrolde dönen durum ID'lerinden birini kullan",
  "Unknown status category {x}. Valid: backlog, todo, in_progress, done":
    "Bilinmeyen durum kategorisi {x}. Geçerli değerler: backlog, todo, in_progress, done",
  "Unknown Jira priority {x}. Use one of the priority names returned by the dry run":
    "Bilinmeyen Jira önceliği {x}. Ön kontrolde dönen öncelik adlarından birini kullan",
  "Unknown priority {x}. Valid: none, low, medium, high, urgent":
    "Bilinmeyen öncelik {x}. Geçerli değerler: none, low, medium, high, urgent",
  "Field {a} cannot be used for story points. Choose a numeric field ID ({b}) or leave points_field empty":
    "{a} alanı hikâye puanı için kullanılamaz. Sayısal bir alan ID'si seç ({b}) ya da points_field alanını boş bırak",
  "Field {a} cannot be used for the start date. Choose a date field ID ({b}) or leave start_date_field empty":
    "{a} alanı başlangıç tarihi için kullanılamaz. Bir tarih alan ID'si seç ({b}) ya da start_date_field alanını boş bırak",
  "Unknown Jira user {x}. Use one of the jira_key values returned by the dry run":
    "Bilinmeyen Jira kullanıcısı {x}. Ön kontrolde dönen jira_key değerlerinden birini kullan",
  "Choose a Kura account before setting add_to_project, or leave add_to_project false":
    "add_to_project değerini açmadan önce bir Kura hesabı seç ya da false bırak",
  "Account {x} is not an active member of this workspace. Invite or activate it first, or leave user_id empty to keep the name as text":
    "{x} hesabı bu çalışma alanının etkin bir üyesi değil. Önce davet et veya etkinleştir ya da adı metin olarak tutmak için user_id alanını boş bırak",
  "A workspace viewer cannot be added as a project member for assignments. Change their workspace role to member first, or leave add_to_project false":
    "Çalışma alanı görüntüleyicisi atamalar için proje üyesi olarak eklenemez. Önce rolünü member yap ya da add_to_project değerini false bırak",
  "Only someone who manages the workspace in the browser can credit other people with their work":
    "Başkalarının işini kendi hesaplarına yalnızca tarayıcıdaki workspace yöneticisi yazabilir",
  "Another project uses or used this key": "Başka bir proje bu key'i kullanıyor veya kullandı",
  "Another project uses or used this key. Choose a different target_key, such as {x}":
    "Başka bir proje bu key'i kullanıyor veya kullandı. {x} gibi başka bir target_key seç",
  'A project needs at least one standard issue type. Set at least one issue type to "standard" with PATCH /imports/{id}/mapping':
    'Bir projede en az bir standart issue türü gerekir. En az bir issue türünü "standard" yap',
  "Finish dates on issues not in a done status are left out":
    "Bitti durumunda olmayan issue'ların bitiş tarihleri dışarıda bırakılır",
  "Custom field {a} ({b}) is not imported": "Özel alan {a} ({b}) içe aktarılmaz",
  "Epic-to-epic parent links become relates links":
    "Epic'ten epic'e üst bağlantılar relates link'ine dönüşür",
  "Custom field texts over 5,000 bytes move to a section at the end of the description":
    "5.000 baytı aşan özel alan metinleri açıklamanın sonundaki bir bölüme taşınır",
  "Field has more than 500 select options; extra options will be left out":
    "Alanda 500'den fazla seçim seçeneği var; fazladan seçenekler dışarıda bırakılacak",
  "{x} option(s) exceed 100 characters and will be shortened":
    "{x} seçenek 100 karakteri aşıyor ve kısaltılacak",
  "Components has more than 500 values; extra options will be left out":
    "Bileşenlerde 500'den fazla değer var; fazladan seçenekler dışarıda bırakılacak",
  "Resolution has more than 500 values; extra options will be left out":
    "Çözümde 500'den fazla değer var; fazladan seçenekler dışarıda bırakılacak",
  "{x} issue(s) have a points value below 0 or above 1,000,000":
    "{x} issue'da puan değeri 0'ın altında veya 1.000.000'un üzerinde",
  "{x} issue(s) have a start date after the due date":
    "{x} issue'da başlangıç tarihi bitiş tarihinden sonra",
  "Archived Jira issues are not read by the search endpoints":
    "Arşivlenmiş Jira issue'ları arama uç noktaları tarafından okunmaz",
  "Workflows are not imported; every status change is allowed":
    "İş akışları içe aktarılmaz; her durum değişikliğine izin verilir",
  "Project roles and permission schemes are not imported; the new project is private":
    "Proje rolleri ve izin şemaları içe aktarılmaz; yeni proje gizlidir",
  "Project lead is reported only and not imported":
    "Proje lideri yalnızca bildirilir, içe aktarılmaz",
  "Issues with a security level are left out; their keys are in import notes only":
    "Güvenlik düzeyi olan issue'lar dışarıda bırakılır; key'leri yalnızca import notlarında tutulur",
  "Comments with visibility restrictions are left out":
    "Görünürlük kısıtı olan yorumlar dışarıda bırakılır",
  "Work logs with visibility restrictions are left out":
    "Görünürlük kısıtı olan süre kayıtları dışarıda bırakılır",
  "Files referenced only by restricted comments or work logs are left out":
    "Yalnızca kısıtlı yorum veya süre kayıtlarında kullanılan dosyalar dışarıda bırakılır",
  "Files not proven visible on issues with an unmatched or colliding-name restricted media reference were left out for safety":
    "Eşleşmeyen veya adı çakışan kısıtlı medya referansı olan issue'larda görünürlüğü kanıtlanamayan dosyalar güvenlik için dışarıda bırakıldı",
  "Issues deleted or moved during the dry run were left out":
    "Ön kontrol sırasında silinen veya taşınan issue'lar dışarıda bırakıldı",
  "Links to restricted, too-large, or deleted issues are left out":
    "Kısıtlı, çok büyük veya silinen issue'lara giden link'ler dışarıda bırakılır",
  "Parent or epic links to restricted, too-large, deleted, or external issues are left out":
    "Kısıtlı, çok büyük, silinen veya harici issue'lara giden üst veya epic bağlantıları dışarıda bırakılır",
  "Component leads and descriptions are reported only":
    "Bileşen liderleri ve açıklamaları yalnızca bildirilir",
  "Remaining time estimates are not imported": "Kalan süre tahminleri içe aktarılmaz",
  "Earlier sprints on multi-sprint issues are reported only":
    "Birden fazla sprint'e bağlı issue'lardaki önceki sprint'ler yalnızca bildirilir",
  "Web links that are not http/https or exceed 2,000 bytes are left out":
    "http/https olmayan veya 2.000 baytı aşan web link'leri dışarıda bırakılır",
  "Watchers are counted only and not subscribed": "İzleyiciler yalnızca sayılır, abone yapılmaz",
  "Votes are counted only": "Oylar yalnızca sayılır",
  "Sprints returned 404 from Jira Agile API": "Sprint'ler Jira Agile API'den 404 döndürdü",
  "Unknown text node or macro {x} kept as readable text":
    "Bilinmeyen metin düğümü veya makro {x} okunabilir metin olarak korundu",
  "Self-hosted Jira does not provide jsdPublic on comments, so internal service-project comments cannot be distinguished":
    "Kendi barındırılan Jira yorumlarda jsdPublic vermediği için iç servis projesi yorumları ayırt edilemez",
  "This Jira project is archived": "Bu Jira projesi arşivlenmiş",
  "Only the most recently started active sprint stays active; others become planned":
    "Yalnızca en son başlayan aktif sprint aktif kalır; diğerleri planlı olur",
  "Subtasks whose parent was left out become the first standard type without a parent":
    "Üst issue'su dışarıda bırakılan alt görevler üst issue olmadan ilk standart türe döner",
  "Texts exceeding 500,000 bytes were truncated": "500.000 baytı aşan metinler kırpıldı",
  "Texts nested deeper than 100 levels were flattened":
    "100 düzeyden derin iç içe metinler düzleştirildi",
  "Issue titles over 300 characters will be trimmed":
    "300 karakteri aşan issue başlıkları kısaltılacak",
  "Work logs outside 1 second to 31 days will be skipped or reported":
    "1 saniye ile 31 gün dışındaki süre kayıtları atlanacak veya bildirilecek",
  "No Jira rank values were found; backlog order will follow issue number":
    "Jira sıralama değeri bulunamadı; backlog sırası issue numarasını izleyecek",
  'Internal Jira service comments will start with "Internal comment in Jira"':
    'İç Jira servis yorumları "Internal comment in Jira" ile başlayacak',
  "Labels differing only in letter case merge into one label in Kura":
    "Yalnızca büyük/küçük harf farkı olan label'lar Kura'da tek label olarak birleşir",
  "Project exceeds the 100,000 issue import limit": "Proje 100.000 issue import sınırını aşıyor",
  "Project exceeds the 1,000,000 item limit (comments, work logs, links, and files)":
    "Proje 1.000.000 öğe sınırını aşıyor (yorumlar, süre kayıtları, link'ler ve dosyalar)",
  "{x} issue(s) exceeded the size or item limit and would be skipped":
    "{x} issue boyut veya öğe sınırını aştı ve atlanacak",
  "File exceeds KURA_MAX_UPLOAD_MB and would be left out":
    "Dosya KURA_MAX_UPLOAD_MB sınırını aşıyor ve dışarıda bırakılacak",
  "Free disk space is smaller than the total size of attachments to copy":
    "Boş disk alanı kopyalanacak ek dosyaların toplam boyutundan küçük",
  "Label exceeds 80 characters and would be refused by Kura":
    "Label 80 karakteri aşıyor ve Kura tarafından reddedilecek",
  "Issues with a security level were left out; keys are listed in restricted_issue_keys":
    "Güvenlik düzeyi olan issue'lar dışarıda bırakıldı; key'ler kısıtlı issue listesinde yer alır",
  "Issues exceeding size or item limits were left out":
    "Boyut veya öğe sınırlarını aşan issue'lar dışarıda bırakıldı",
  "Issues deleted or moved during the import were left out":
    "Import sırasında silinen veya taşınan issue'lar dışarıda bırakıldı",
  "Import stopped at the 100,000 issue limit; remaining issues were left out":
    "Import 100.000 issue sınırında durdu; kalan issue'lar dışarıda bırakıldı",
  "Import stopped at the 1,000,000 item limit; remaining issues were left out":
    "Import 1.000.000 öğe sınırında durdu; kalan issue'lar dışarıda bırakıldı",
  "Previously imported issues deleted in Kura were not recreated":
    "Önceden içe aktarılıp Kura'da silinen issue'lar yeniden oluşturulmadı",
  "Previously imported issues changed in Jira after the earlier run; Kura copies stayed unchanged":
    "Önceden içe aktarılan issue'lar önceki çalışmadan sonra Jira'da değişti; Kura kopyaları değişmedi",
  "Issues whose Jira number was already taken in Kura received the next free number":
    "Jira numarası Kura'da dolu olan issue'lar bir sonraki boş numarayı aldı",
  "Comments with visibility restrictions were left out":
    "Görünürlük kısıtı olan yorumlar dışarıda bırakıldı",
  'Internal Jira service comments start with "Internal comment in Jira"':
    'İç Jira servis yorumları "Internal comment in Jira" ile başlar',
  "Work logs with visibility restrictions were left out":
    "Görünürlük kısıtı olan süre kayıtları dışarıda bırakıldı",
  "Work logs outside 1 second to 31 days were left out":
    "1 saniye ile 31 gün dışındaki süre kayıtları dışarıda bırakıldı",
  "Epic-to-epic parent links became relates links":
    "Epic'ten epic'e üst bağlantılar relates link'ine dönüştü",
  "Subtasks whose parent was left out became standard issues without a parent":
    "Üst issue'su dışarıda bırakılan alt görevler üst issue olmadan standart issue'ya dönüştü",
  "Parent links to left-out or cyclic issues were left out":
    "Dışarıda bırakılan veya döngü oluşturan üst bağlantılar dışarıda bırakıldı",
  "Links to left-out issues were left out":
    "Dışarıda bırakılan issue'lara giden link'ler dışarıda bırakıldı",
  "Cross-project links keep a Jira link placeholder until the other project is imported":
    "Diğer proje içe aktarılana kadar başka projeye giden link'ler bir Jira link yer tutucusu korur",
  "Cross-project links connected to imported issues in the same workspace":
    "Başka projeye giden link'ler aynı workspace'teki içe aktarılan issue'lara bağlandı",
  "Web links that were not http/https or exceeded 2,000 bytes were left out":
    "http/https olmayan veya 2.000 baytı aşan web link'leri dışarıda bırakıldı",
  "Extra active sprints were set to planned because Kura allows one active sprint":
    "Kura tek aktif sprint'e izin verdiği için fazladan aktif sprint'ler planlı yapıldı",
  "Earlier sprints on multi-sprint issues were not assigned":
    "Birden fazla sprint'e bağlı issue'lardaki önceki sprint'ler atanmadı",
  "Finish dates on issues not in a done status were left out":
    "Bitti durumunda olmayan issue'ların bitiş tarihleri dışarıda bırakıldı",
  "Custom field texts over 5,000 bytes moved to sections at the end of the description":
    "5.000 baytı aşan özel alan metinleri açıklamanın sonundaki bölümlere taşındı",
  "Story points outside 0 to 1,000,000 were left empty":
    "0 ile 1.000.000 dışındaki story points değerleri boş bırakıldı",
  "Start dates after due dates were left empty":
    "Bitiş tarihinden sonraki başlangıç tarihleri boş bırakıldı",
  "Issue titles over 300 characters were trimmed": "300 karakteri aşan issue başlıkları kısaltıldı",
  "Texts over 500,000 bytes were truncated": "500.000 baytı aşan metinler kırpıldı",
  "Deeply nested texts over 100 levels were flattened":
    "100 düzeyden derin iç içe metinler düzleştirildi",
  "Labels over 80 characters were left out": "80 karakteri aşan label'lar dışarıda bırakıldı",
  'Unmatched assignees or assignees without project access were stored in "Assignee in Jira"':
    'Eşleşmeyen veya proje erişimi olmayan atananlar "Assignee in Jira" alanına yazıldı',
  "Watchers were counted only and not subscribed": "İzleyiciler yalnızca sayıldı, abone yapılmadı",
  "Votes were counted only": "Oylar yalnızca sayıldı",
  "Only someone who manages the workspace in the browser can credit work to other accounts; other names were kept as text":
    "Başkalarının hesabına iş yazmayı yalnızca tarayıcıdaki workspace yöneticisi yapabilir; diğer adlar metin olarak tutuldu",
  "No Jira rank values were found; backlog order follows issue number":
    "Jira sıralama değeri bulunamadı; backlog sırası issue numarasını izliyor",
  "Attachment downloads are not included in this import step":
    "Ek dosya indirme bu import adımına dahil değil",
  "Files used only by restricted comments or work logs were left out":
    "Yalnızca kısıtlı yorum veya süre kayıtlarında kullanılan dosyalar dışarıda bırakıldı",
  "Files not proven visible on issues with unmatched or colliding-name restricted media references were left out":
    "Eşleşmeyen veya adı çakışan kısıtlı medya referansı olan issue'larda görünürlüğü kanıtlanamayan dosyalar dışarıda bırakıldı",
  "Files exceeding KURA_MAX_UPLOAD_MB were left out; names and sizes are in import notes":
    "KURA_MAX_UPLOAD_MB sınırını aşan dosyalar dışarıda bırakıldı; ad ve boyutları import notlarında",
  "Files no longer available in Jira were left out; names and sizes are in import notes":
    "Jira'da artık bulunmayan dosyalar dışarıda bırakıldı; ad ve boyutları import notlarında",
  "Files with disallowed addresses, redirects, or refused downloads were left out; names and sizes are in import notes":
    "İzin verilmeyen adresi, redirect'i olan veya indirmesi reddedilen dosyalar dışarıda bırakıldı; ad ve boyutları import notlarında",
  "Files that failed to download after retries were left out; names and sizes are in import notes":
    "Tekrar denemelere rağmen indirilemeyen dosyalar dışarıda bırakıldı; ad ve boyutları import notlarında",
  "History entries exceeding the upload limit were left out":
    "Yükleme sınırını aşan geçmiş kayıtları dışarıda bırakıldı",
  "History items that could name a left-out issue, comment, work log or file were not saved":
    "Dışarıda bırakılan bir issue, yorum, iş kaydı veya dosyanın adını verebilecek geçmiş kayıtları kaydedilmedi",
  "Jira no longer returns the change history of these issues (deleted, moved or not visible); their keys are in the import notes":
    "Jira bu issue'ların değişiklik geçmişini artık vermiyor (silinmiş, taşınmış veya görünmüyor); key'leri import notlarında",
  "Priorities merged into {a}: {b}": "{a} olarak birleştirilen öncelikler: {b}",
  'Jira link type "{x}" became relates': '"{x}" Jira link türü relates oldu',
};

/** Built-in field names used in standard_unmet messages (internal/service/standards.go). */
export const standardFieldDetails: Record<string, string> = {
  assignee: "atanan",
  priority: "öncelik",
  "due date": "bitiş tarihi",
  "start date": "başlangıç tarihi",
  estimate: "tahmin",
  labels: "label'lar",
};

/**
 * Parts emitted by describeNoNextEvent / computeNoNextSinceAt after "No next event: ",
 * kept separate so short status/state words cannot match unrelated server details.
 */
export const noNextDetails: Record<string, string> = {
  todo: "yapılacak",
  "to do": "yapılacak",
  "in progress": "sürüyor",
  "in review": "incelemede",
  review: "incelemede",
  doing: "sürüyor",
  backlog: "backlog",
  done: "bitti",
  open: "açık",
  draft: "taslak",
  closed: "kapalı",
  merged: "merge edildi",
  queued: "sırada",
  running: "çalışıyor",
  waiting: "bekliyor",
  failed: "başarısız",
  stopped: "durduruldu",
  canceled: "iptal edildi",
  ok: "ok",
  changes: "değişiklik istiyor",
  assigned: "atama",
  answered: "cevap",
  comment: "yorum",
  mentioned: "mention",
  ci: "CI",
  message: "mesaj",
  agent_message: "agent mesajı",
  merge: "merge",
  resume: "devam",
  conflict: "conflict",
  child_done: "alt issue bitti",
  child_question: "alt issue sorusu",
  child_failed: "alt issue fail",
  lead_waiting: "bekleyen iş",
  lead_stuck: "takılan iş",
  "pull request #{n} {s} with no checks reported": "pull request #{n} {s}, check bildirilmedi",
  "pull request #{n} {s} and failing": "pull request #{n} {s} ve başarısız",
  "pull request #{n} {s} and green": "pull request #{n} {s} ve yeşil",
  "pull request #{n} {s}": "pull request #{n} {s}",
  "verdict ok (followed update)": "karar: ok (güncelleme sonrası)",
  "verdict {v} on older head": "eski commit'te karar: {v}",
  "verdict {v}": "karar: {v}",
  "no verdict": "karar yok",
  "merge wake has no hold and no due time": "merge uyandırmasında bekletme ve süre yok",
  "release hold is no longer planned": "release bekletmesi artık planlı değil",
  "reason hold ran out": "gerekçe bekletmesi doldu",
  "follow hold has no active update merge": "takip bekletmesinde etkin güncelleme merge'i yok",
  "merge wake due time passed": "merge uyandırma süresi geçti",
  "merge wake ({k}) started no job": "merge uyandırması ({k}) job başlatmadı",
  "automatic merge tries used up and not named":
    "otomatik merge denemeleri tükendi ve bildirilmedi",
  "update merge ended in conflict": "güncelleme merge'i conflict ile bitti",
  "owed review waits for no open job": "borçlu review açık bir job beklemiyor",
  "no pull request": "pull request yok",
  "no review job": "review job'ı yok",
  "no merge job": "merge job'ı yok",
  "last job {s} ({r})": "son job {s} ({r})",
  "no open job": "açık job yok",
  "queued job start time passed": "sıradaki job'ın başlangıç zamanı geçti",
  "runner is away and not reported": "runner çevrimdışı ve bildirilmedi",
  "named merge notice expired": "bildirilen merge uyarısının süresi doldu",
  "update merge start time passed": "güncelleme merge'inin başlangıç zamanı geçti",
  "update merge sent with no answer": "güncelleme merge'i gönderildi ama yanıt gelmedi",
  "talk waiter deadline passed": "konuşma bekleme süresi geçti",
  "This job works on text from outside. It cannot change the title, description, text or URL fields or link titles of an issue that is not from outside itself, because such a change cannot be marked. Write it in a comment or a handover note instead.":
    "Bu job dışarıdan gelen metinle çalışıyor. Kendisi dışarıdan gelmeyen bir issue'nun başlığını, açıklamasını, metin ya da URL alanlarını ve link başlıklarını değiştiremez, çünkü böyle bir değişiklik işaretlenemez. Bunun yerine yorum ya da handover notu yaz",
  "This job works on text from outside and cannot change the text of a wiki page. Write what should change as a comment on the page or on your issue.":
    "Bu job dışarıdan gelen metinle çalışıyor ve bir wiki sayfasının metnini değiştiremez. Neyin değişmesi gerektiğini sayfaya ya da kendi issue'na yorum olarak yaz",
  "This job works on text from outside and cannot add files or time notes to a page, or to an issue that is not from outside itself. Write it in a comment or a handover note instead.":
    "Bu job dışarıdan gelen metinle çalışıyor; sayfaya ya da kendisi dışarıdan gelmeyen bir issue'ya dosya veya süre notu ekleyemez. Bunun yerine yorum ya da handover notu yaz",
  "This job works on text from outside and adds to an issue that is not from outside itself only the address of the pull request of its own issue, without a title. Write other addresses in a comment or a handover note.":
    "Bu job dışarıdan gelen metinle çalışıyor; kendisi dışarıdan gelmeyen bir issue'ya yalnızca kendi issue'sunun pull request adresini, başlıksız ekler. Diğer adresleri yoruma ya da handover notuna yaz",
  "This job works on text from outside and changes only comments that already carry that mark. Add a new comment instead.":
    "Bu job dışarıdan gelen metinle çalışıyor ve yalnızca bu işareti zaten taşıyan yorumları değiştirir. Bunun yerine yeni bir yorum ekle",
};

export const releaseStallDetails: Record<string, string> = {
  prefix: "Dış engelleyicileri bekleyen açık görevler: {x}",
  entry: "{x} (engelleyen: {y})",
  hiddenOne: "{x} gizli engelleyici",
  hiddenMany: "{x} gizli engelleyici",
  more: "{x} ve {y} tane daha",
};
