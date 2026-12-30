import type { howTo as english } from "../en/how-to";
import type { Translation } from "../types";

export const howTo: Translation<typeof english> = {
  button: "Nasıl çalışır",
  steps: "Adımlar",
  example: "Örnek",
  next: "Sonraki adım",

  "runners.title": "Runner'lar nasıl çalışır",
  "runners.summary":
    "Runner, Kura agent'larını kendi bilgisayarında veya yönettiğin bir container'da çalıştırır. Kura'ya dışa doğru HTTPS ile bağlanır, yalnızca senin agent'larını çalıştırır ve giriş dosyalarını o makinede tutar.",
  "runners.step1":
    "`kura runner install claude` (veya `codex`, `antigravity`, `opencode`) ile bir agent programı kur, ardından orada giriş yap (örneğin `claude auth login`).",
  "runners.step2":
    "Tek kullanımlık eşleştirme komutunu (10 dakika geçerli) almak için Runner bağla seçeneğine tıkla ve o makinede çalıştır.",
  "runners.step3":
    "`kura runner status` ile kontrol et, sonra `kura runner` (veya `kura runner autostart on`) başlat. Çalışan bir runner'da giriş yaptıktan sonra Tekrar kontrol et kullan.",
  "runners.example": "kura runner pair https://kura.example CODE",
  "runners.exampleNote": "Özel bir ad seçmek için adresten önce `--name` ekle.",
  "runners.next":
    "Runner bağla seçeneğine tıkla, verilen komutu çalıştır ve bir projenin Agent'lar sayfasında agent ekle.",

  "team.title": "Agent ekibin nasıl çalışır",
  "team.summary":
    "Agent'ların burada kendi başına çalışır: en üstteki issue'yu böler, alttakiler kodu yazar. Her kişinin projede kendi ekibi vardır ve ekip o kişinin runner'ında çalışır.",
  "team.step1":
    "Agent ekle seçeneğine tıkla, runner'ında giriş yapılmış bir program ve istersen bir model seç. İlk agent en üstte durur.",
  "team.step2":
    "Bir agent'a çalışacak olanları eklemek için altındaki artıya tıkla. Üsttekinin yönetmesi için gereken ayarlar kendiliğinden açılır.",
  "team.step3":
    "Issue'yu en üstteki agent'a ver ya da agent'ı seçip chat'ine yaz. İşi o dağıtır ve sonucu orada bildirir.",
  "team.example": "Lead -> Coder, Coder, Reviewer",
  "team.exampleNote":
    "Başlamak için tek agent yeterli. Aynı anda daha çok iş daha çok token harcar.",
  "team.next": "İlk agent'ını ekle, ona küçük bir issue ver ve chat'te nasıl çalıştığını izle.",

  "docsServers.title": "Dokümantasyon server'ları nasıl çalışır",
  "docsServers.summary":
    "Dokümantasyon server'ları, projenin Internet ayarı Docs, Read veya Open olduğunda sahip olduğun agent'lara harici kütüphane ve framework dokümanlarına okuma erişimi verir.",
  "docsServers.step1":
    "Yerleşik context7 server'ını açık tut veya başka bir herkese açık HTTPS dokümantasyon server'ı eklemek için Server ekle seçeneğine tıkla.",
  "docsServers.step2":
    "Server kimlik doğrulama istiyorsa isteğe bağlı bir bearer key gir. Key'ler gizli saklanır ve yalnızca kendi runner'ına gönderilir.",
  "docsServers.step3":
    "Yeni job'larda sahip olduğun tüm agent'lara göndermeyi durdurmak için bir server'ı istediğin zaman kapat.",
  "docsServers.example": "https://docs.example.com/mcp",
  "docsServers.exampleNote": "https ve herkese açık bir adres kullanmalı. Adı kura olamaz.",
  "docsServers.next":
    "Server'ın açık olduğunu doğrula, ardından bir projenin Agent'lar için ayarlarında Docs, Read veya Open seç.",

  "apiKeys.title": "API key'ler nasıl çalışır",
  "apiKeys.summary":
    "API key'ler, script'lerin, CI workflow'larının ve agent'ların Kura API'sini doğrudan çağırmasını sağlar. Senin adına bağlanan programlar bunun yerine kendi sayfasındaki tarayıcı girişini kullanır.",
  "apiKeys.step1":
    "API key oluştur seçeneğine tıkla ve key'in senin adına mı yoksa bir agent'ın adına mı çalışacağını seç.",
  "apiKeys.step2":
    "Yalnızca gereken yetkileri (Okuma, Yazma, Silme), projeleri ve isteğe bağlı bitiş tarihini seç.",
  "apiKeys.step3":
    "Oluşturulduğunda key'i hemen kopyala (yalnızca bir kez gösterilir). Erişimi durdurmak için istediğin zaman buradan iptal et.",
  "apiKeys.example": "Authorization: Bearer kura_...",
  "apiKeys.exampleNote": "API veya CI isteklerinde key'i bearer token olarak gönder.",
  "apiKeys.next":
    "Otomasyon veya bir agent için API key oluştur ve gizli değeri CI ya da script kasanda sakla.",

  "members.title": "Kişi davet etme nasıl çalışır",
  "members.summary":
    "Üyeler bu workspace'e role göre erişir: Owner ve Admin ayarları ve kişileri yönetir, Member issue ve sayfa düzenler, Viewer yalnızca okur.",
  "members.step1": "Kişi davet et seçeneğine tıkla ve e-posta adresini gir.",
  "members.step2":
    "Rolünü seç. Member ve Viewer rolleri yalnızca seçilen projelerle sınırlandırılabilir.",
  "members.step3":
    "Tek kullanımlık davet linkini kopyalayıp ilet veya aşağıdan açık davetleri yenile ya da geri çek.",
  "members.example": "Member · Sınırlı: Mobile App, Web App",
  "members.exampleNote": "Sınırlı üyeler workspace şablonlarını ve diğer projeleri göremez.",
  "members.next":
    "İlk davet linkini oluşturmak için Kişi davet et seçeneğine tıkla ve ekip arkadaşınla paylaş.",

  "workspaceStandards.title": "Workspace standartları nasıl çalışır",
  "workspaceStandards.summary":
    "Standartlar, issue'ların backlog'dan çıkmadan veya bir agent'a gitmeden önce, wiki sayfalarının ise yayınlanmadan önce eksiksiz olmasını sağlayan isteğe bağlı kontrollerdir. Varsayılan olarak kapalıdır.",
  "workspaceStandards.step1":
    "Bir issue tipi (Bug veya Story gibi) için başlık, alan ya da bitiş kuralları eklemek üzere bir standardı düzenle veya oluştur.",
  "workspaceStandards.step2":
    "Workspace'i takip eden projelerde uygulamak için Standartları denetle seçeneğini aç. Eski issue'lar durumunu korur ve eksikse işaretlenir.",
  "workspaceStandards.step3":
    "Yalnızca takvim ve timeline için tarih istiyorsan Yeni issue'ların başlangıç ve bitiş tarihi olsun ayarını ayrı olarak aç.",
  "workspaceStandards.example": "Bug: Steps to reproduce + Priority",
  "workspaceStandards.exampleNote":
    "Eski issue'ları atlamak için Yalnızca bundan sonra oluşturulan issue'lar seçeneğini işaretle.",
  "workspaceStandards.next":
    "Aşağıdaki Bug, Epic, Story ve Task standartlarını gözden geçir, hazır olduğunda Standartları denetle seçeneğini aç.",

  "projectStandards.title": "Proje standartları nasıl çalışır",
  "projectStandards.summary":
    "Proje standartları, bu projenin workspace ayarını takip edip etmeyeceğini, kontrolleri kendisi açıp kapatacağını veya bir issue tipinin standardını değiştireceğini belirler.",
  "projectStandards.step1":
    "Bu projede standartları denetle ayarından Workspace'i takip et, Açık veya Kapalı seç.",
  "projectStandards.step2":
    "Bir issue tipine tıklayarak workspace standardını projeye özel bir standartla değiştir veya workspace sürümüne geri dön.",
  "projectStandards.step3":
    "Yalnızca bu proje için tarih zorunluluğu açmak veya kapatmak istiyorsan Yeni issue'ların başlangıç ve bitiş tarihi olsun ayarını kullan.",
  "projectStandards.example": "Bug: Kendi standardı · 3 bölüm",
  "projectStandards.exampleNote":
    "Merge edilmiş kod gibi bitiş kuralları yalnızca repository bağlı projelerde geçerlidir.",
  "projectStandards.next":
    "Yukarıdan proje ayarını seç, ardından farklı kural gereken issue tiplerini özelleştir.",

  "github.title": "GitHub bağlantıları nasıl çalışır",
  "github.summary":
    "Workspace'e GitHub bağlamak; projelerin pull request, commit, release, GitHub issue'ları ve agent branch'leri için repository bağlamasını sağlar.",
  "github.step1":
    "GitHub bağla seçeneğine tıkla ve hesabını ya da organizasyonu seç. GitHub App oluşturmak önerilir.",
  "github.step2":
    "App'ler webhook'ları anında iletir, build sonuçlarını gösterir ve agent'ların pull request açmasına izin verir. Fine-grained token'lar salt okunurdur ve 5 dakikada bir kontrol edilir.",
  "github.step3": "GitHub üzerinde app veya token'ın okuyabileceği repository'leri seç.",
  "github.example": "github.com/example-org (GitHub App)",
  "github.exampleNote": "GitHub bu sunucuya ulaşamazsa Kura 5 dakikada bir kontrol etmeye geçer.",
  "github.next":
    "GitHub bağla seçeneğine tıkla, ardından bir repository bağlamak için projenin Kod ayarlarını aç.",

  "code.title": "Repository bağlama nasıl çalışır",
  "code.summary":
    "Bir GitHub repository'si bağlamak, pull request, commit, build ve release'leri doğrudan bu projedeki issue'larla ilişkilendirir ve agent'ların kod işlerini açar.",
  "code.step1": "Henüz bağlı hesap yoksa önce workspace ayarlarından bir GitHub hesabı bağla.",
  "code.step2":
    "Repository bağla seçeneğine tıkla, repository'yi seç ve pull request açıldığında veya merge edildiğinde uygulanacak durum geçişlerini belirle.",
  "code.step3":
    "GitHub release veya tag'lerini eşitlemek için Release'leri takip et ayarını, issue'ları almak için Issue'ları devral ayarını aç.",
  "code.example": "PR açıldı -> In Review · PR merge edildi -> Done",
  "code.exampleNote":
    "Dış katkı yapanların açtığı issue'lar kabul edilene kadar GitHub'dan bölümünde bekler.",
  "code.next":
    "Yukarıdan bir repository bağla veya önce hesap bağlamak için workspace GitHub ayarlarını aç.",

  "errorSources.title": "Error source'lar nasıl çalışır",
  "errorSources.summary":
    "Error source'lar, uptime ve monitoring tool'larının hataları otomatik tekilleştirme ile doğrudan bu projede issue olarak açabileceği özel bir webhook adresi oluşturur.",
  "errorSources.step1":
    "Source ekle seçeneğine tıkla, bir ad ver ve saatlik en fazla yeni issue sınırını (1–100, varsayılan 10) belirle.",
  "errorSources.step2":
    "Oluşturulduğunda webhook URL ve kura_err_ token'ını hemen kopyala. Token'ı Bearer header olarak veya URL içinde gönder.",
  "errorSources.step3":
    "Yeni hata issue'ları bir yazar kabul edene kadar dış kaynaklı işaretli kalır; böylece güvenilmeyen veriler agent'ları otomatik başlatmaz.",
  "errorSources.example": "POST /api/v1/errors (Bearer kura_err_...)",
  "errorSources.exampleNote":
    "Uptime Kuma ve Better Stack'in varsayılan webhook formatları da kabul edilir.",
  "errorSources.next":
    "Source ekle seçeneğine tıkla, üretilen URL ve token'ı kopyalayıp monitoring tool'una yapıştır.",

  "forAgents.title": "Proje agent ayarları nasıl çalışır",
  "forAgents.summary":
    "Bu sayfa agent'ların proje hakkında neleri bileceğini, ne zaman onay isteyeceğini ve bağlı runner'ların burada job çalıştırıp çalıştıramayacağını kontrol eder.",
  "forAgents.step1":
    "Ortak proje rehberini Agent'ların burada bilmesi gerekenler alanına yaz (repository, kontroller, kurallar). Buraya asla şifre veya key yazma.",
  "forAgents.step2":
    "Kodlamadan önce onay gereken issue tipleri için Önce plan seçeneğini aç ve yanıtsız kalan koşular için sessiz kalma sürelerini ayarla.",
  "forAgents.step3":
    "Runner ve repository bağladıktan sonra Burada agent çalıştır seçeneğini aç, ardından Git yetkisi, Internet modu, build ve secret guard kurallarını gözden geçir.",
  "forAgents.example": "Yetki: Pull request · Internet: Docs",
  "forAgents.exampleNote":
    "Docs ayarı web search ve dokümantasyon server'larına izin verir; sayfa açmayı ve shell network'ü kapalı tutar.",
  "forAgents.next":
    "Yukarıda proje talimatlarını kaydet, runner ve repository hazır olunca Burada agent çalıştır seçeneğini aç.",

  "transitions.title": "Durum geçişleri nasıl çalışır",
  "transitions.summary":
    "Geçişler, bir issue'yu bir durumdan diğerine kimin taşıyabileceğini sınırlar. Varsayılan olarak tüm geçişler herkese açıktır.",
  "transitions.step1":
    "Her geçişi açık bırakmak için hücreleri boş bırak veya kısıtlamak istediğin hücrelerde Üyeler ya da Yöneticiler seç.",
  "transitions.step2":
    "Tek bir kural bile ayarlandığında, hedef sütunun Herhangi bir durum satırıyla eşleşmeyen tüm boş geçişler Hiç kimse olur.",
  "transitions.step3":
    "Uygulamak için Geçişleri kaydet, tüm kuralları kaldırmak için Her geçişe izin ver seçeneğine tıkla.",
  "transitions.example": "In Review -> Done: Yöneticiler",
  "transitions.exampleNote":
    "Kaydetmeden önce gereken hiçbir geçişin Hiç kimse olarak kalmadığından emin ol.",
  "transitions.next":
    "Yalnızca izin vermek istediğin geçişleri ayarla, her satırı kontrol et ve Geçişleri kaydet seçeneğine tıkla.",

  "releasesSettings.title": "Release otomasyonu nasıl çalışır",
  "releasesSettings.summary":
    "Release'ler elle yönetilebilir, bağlı bir GitHub repository'sinden eşitlenebilir veya GitHub Actions ile sürüm tag'i push edildiğinde otomatik yayınlanabilir.",
  "releasesSettings.step1":
    "Yeni biten issue'ları sıradaki planlı sürüme eklemek için Biten issue'lar sıradaki release'e kendiliğinden girsin seçeneğini aç.",
  "releasesSettings.step2":
    "Kod ayarlarından GitHub release takibi açıksa release ve tag'ler otomatik eşitlenir; aşağıdaki workflow dosyasına gerek kalmaz.",
  "releasesSettings.step3":
    "Aksi hâlde yazma yetkili bir API key oluştur, GitHub Actions secrets altında KURA_KEY olarak kaydet ve aşağıdaki workflow dosyasını ekle.",
  "releasesSettings.example": "git tag v1.4.0 && git push origin v1.4.0",
  "releasesSettings.exampleNote":
    "Actions workflow'unun yayın yapabilmesi için GitHub bu sunucuya ulaşabilmeli.",
  "releasesSettings.next":
    "İlk sürümünü planlamak için Release'leri aç seçeneğine tıkla veya aşağıdaki adımlarla tag yayınlamayı kur.",

  "releases.title": "Release'ler nasıl çalışır",
  "releases.summary":
    "Release'ler, biten issue'ları tarih ve notlarla sürümler altında toplar. Sürüm çıktığında notlar biten issue'lardan oluşturulabilir veya GitHub'dan alınabilir.",
  "releases.step1":
    "Sıradaki sürümün adını yaz (örneğin v1.0.0), isteğe bağlı tarih belirle ve planlamak için Oluştur seçeneğine tıkla.",
  "releases.step2":
    "Issue'ları elle ekle veya biten issue'ların sıradaki planlı sürüme katılması için Release ayarlarında otomatik eklemeyi aç.",
  "releases.step3":
    "Sürüm yayınlandığında tarihi kaydetmek, notları yazmak ve webhook'ları bilgilendirmek için Yayımla seçeneğine tıkla.",
  "releases.example": "v1.0.0 · 2026-12-31 · 8 biten issue",
  "releases.exampleNote":
    "Proje bir GitHub repository'sini takip ediyorsa release ve tag'ler burada otomatik görünür.",
  "releases.next":
    "İlk planlı release'ini oluşturmak için bir issue bitir veya yukarıya bir sürüm adı gir.",

  "webhooks.title": "Webhook'lar nasıl çalışır",
  "webhooks.summary":
    "Webhook'lar, Kura'da değişiklik olduğunda başka bir servise imzalı HTTPS POST event'leri gönderir. Gövde yalnızca ID, key ve alan adlarını taşır; kullanıcıların yazdığı metinleri göndermez.",
  "webhooks.step1":
    "Webhook oluştur seçeneğine tıkla, hedef HTTPS adresini gir ve workspace, proje veya tek agent kapsamı seç.",
  "webhooks.step2":
    "Gönderilecek olayları seç, ardından X-Kura-Signature header'larını doğrulamak için imza gizli anahtarını oluşturulduğunda hemen kopyala.",
  "webhooks.step3":
    "Yanıtları görmek veya başarısız gönderimleri yeniden denemek için satır menüsünden Test gönder ve Teslimatlar ekranını kullan.",
  "webhooks.example": "X-Kura-Signature: sha256=<hmac-sha256>",
  "webhooks.exampleNote":
    "Bir agent seçildiğinde yalnızca o agent'ı uyandıran veya durduran olaylar gönderilir.",
  "webhooks.next":
    "Webhook oluştur seçeneğine tıkla, imza gizli anahtarını alıcı servisinde sakla ve Test gönder çalıştır.",

  "automations.title": "Otomasyonlar nasıl çalışır",
  "automations.summary":
    "Otomasyonlar bu projede bir değişiklik olduğunda, bir issue geciktiğinde, bir release yayımlandığında veya zamanlamayla işlem çalıştırır. Her otomasyon, onu oluşturan ya da davranışını en son değiştiren kişi adına çalışır; çok sık çalışırsa veya üst üste hata verirse durur.",
  "automations.step1":
    "Yeni otomasyon seçeneğine tıkla ve ne zaman çalışacağını seç: bir issue ya da pull request olayı, yayımlanan bir release veya bir zamanlama.",
  "automations.step2":
    "Hangi issue'ların eşleşeceğini daraltmak için isteğe bağlı koşullar ekle, ardından bir veya daha fazla işlem seç (alanları değiştir, yorum ekle, issue oluştur, bağla, bildir veya agent başlat).",
  "automations.step3":
    "Hiçbir şeyi değiştirmeden son geçmiş üzerinde denemek için Dene seçeneğini kullan, kaydet ve hazır olduğunda etkinleştir.",
  "automations.example": "Acil Bug -> Agent başlat",
  "automations.exampleNote":
    "Tek bir çalışma tüm işlemleri tek adımda uygular ve bir zincir 3 otomasyondan sonra durur.",
  "automations.next":
    "Yeni bir otomasyon eklemek için Yeni otomasyon seçeneğine tıkla veya mevcut bir otomasyonu açıp ayarlarını, çalışmalarını ve denemesini incele.",
};
