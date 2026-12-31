import { en } from "./en";
import { getLocale, setLocale, t, translateDetail } from "./index";
import { tr } from "./tr";
import type { Plural } from "./types";

const variablesIn = (message: string | Plural) => {
  const text = typeof message === "string" ? message : `${message.one} ${message.other}`;
  return [...new Set(text.match(/\{\w+\}/g))].sort();
};

describe("t", () => {
  it("fills in variables", () => {
    expect(t("common.project.progress", { done: 3, total: 12 })).toBe("3 of 12 done");
  });

  it("picks the plural form and formats the number", () => {
    expect(t("common.nav.unread", { count: 1 })).toBe("1 unread notification");
    expect(t("common.nav.unread", { count: 1200 })).toBe("1,200 unread notifications");
  });

  it("follows the chosen language", () => {
    setLocale("tr");
    expect(t("common.save")).toBe("Kaydet");
    expect(t("common.nav.unread", { count: 1200 })).toBe("1.200 okunmamış bildirim");
  });

  it("ignores a language it does not have", () => {
    setLocale("de");
    expect(getLocale()).toBe("en");
  });
});

describe("Turkish texts", () => {
  for (const [area, english] of Object.entries(en)) {
    it(`use the same variables as English in ${area}`, () => {
      const turkish = tr[area as keyof typeof tr] as Record<string, string | Plural>;
      for (const [key, message] of Object.entries(english as Record<string, string | Plural>)) {
        expect({ key, variables: variablesIn(turkish[key] ?? "") }).toEqual({
          key,
          variables: variablesIn(message),
        });
      }
    });
  }
});

describe("details of the server", () => {
  const sources = import.meta.glob<string>("../../../internal/service/*.go", {
    query: "?raw",
    import: "default",
    eager: true,
  });

  it("stay as they are in English", () => {
    expect(translateDetail("Name is required")).toBe("Name is required");
  });

  it("are translated with the names in them", () => {
    setLocale("tr");
    expect(translateDetail("Sprint name is required")).toBe("Sprint adı gerekli");
    expect(translateDetail("Severity is required")).toBe("Severity gerekli");
    expect(translateDetail("This URL cannot be used: URL must use https")).toBe(
      "Bu URL kullanılamaz: URL https ile başlamalı",
    );
    expect(
      translateDetail(
        "Author job (queued) is still open on KUR-12 for this pull request; wait for it, or stop it with stop_agent_job",
      ),
    ).toBe(
      "Author job (queued), KUR-12 üzerinde bu pull request için hâlâ açık; bekle ya da stop_agent_job ile durdur",
    );
    expect(
      translateDetail(
        "PR #78 has commit abc1234 that was not pushed by Kura; review or revert it, or move the issue yourself to continue",
      ),
    ).toBe(
      "PR #78, Kura tarafından push edilmemiş abc1234 commit'ini içeriyor; devam etmek için incele, geri al ya da issue'yu kendin taşı",
    );
    expect(
      translateDetail(
        "Review limit reached (3/3 reviews requesting changes); a manager can raise review rounds in project settings, or a person can reassign the issue or retry a waiting, failed, stopped, or canceled job",
      ),
    ).toBe(
      "Review sınırına ulaşıldı (3/3 değişiklik isteyen review); bir yönetici proje ayarlarında review turunu artırabilir ya da bir kişi issue'yu yeniden atayabilir veya bekleyen, fail olan, durdurulmuş ya da iptal edilmiş bir job'ı yeniden deneyebilir",
    );
    expect(translateDetail("The title is too long")).toBe("Başlık çok uzun");
    expect(translateDetail('"Severity" is no custom field of this project')).toBe(
      '"Severity", bu projede bir özel alan değil',
    );
    expect(translateDetail('Unknown trigger "bogus". Use one of issue.created, schedule')).toBe(
      'Tanınmayan tetikleyici: "bogus". Şunlardan birini kullan: issue.created, schedule',
    );
    expect(translateDetail('Unknown field "bogus". Use field:ID or one of title')).toBe(
      'Tanınmayan alan: "bogus". field:ID ya da şunlardan birini kullan: title',
    );
    expect(translateDetail("3 runs in a row failed (last: boom)")).toBe(
      "Üst üste 3 çalışma başarısız oldu (son: boom)",
    );
    expect(translateDetail("Notified 2")).toBe("2 kişiye bildirildi");
    expect(translateDetail("Action 1: Not found, or you do not have access to it")).toBe(
      "1. işlem: Bulunamadı ya da erişim yetkin yok",
    );
    expect(translateDetail("Action 2: You are not allowed to start this agent")).toBe(
      "2. işlem: Bu agent'ı başlatma yetkin yok",
    );
    expect(translateDetail("Action 3: You do not have permission to do this")).toBe(
      "3. işlem: Bunu yapmak için yetkin yok",
    );
    for (const [detail, want] of [
      ["The rule was switched off before it began", "Çalışma başlamadan otomasyon kapatıldı"],
      ["The automation was switched off before it began", "Çalışma başlamadan otomasyon kapatıldı"],
      [
        "The trigger of the rule was changed before it began",
        "Başlamadan önce otomasyonun tetikleyicisi değişti",
      ],
      [
        "The trigger of the automation was changed before it began",
        "Başlamadan önce otomasyonun tetikleyicisi değişti",
      ],
      [
        "Rules and the agents they start followed each other 3 times. The chain ends here",
        "Otomasyonlar ve başlattıkları agent'lar 3 kez birbirini izledi. Zincir burada bitiyor",
      ],
      [
        "Automations and the agents they start followed each other 3 times. The chain ends here",
        "Otomasyonlar ve başlattıkları agent'lar 3 kez birbirini izledi. Zincir burada bitiyor",
      ],
      [
        "The rule started an agent 10 times within a day, which is the most",
        "Otomasyon bir günde 10 kez agent başlattı, en fazla bu kadar olabilir",
      ],
      [
        "The automation started an agent 10 times within a day, which is the most",
        "Otomasyon bir günde 10 kez agent başlattı, en fazla bu kadar olabilir",
      ],
      [
        "The history does not keep when checks of a pull request became red, so this cannot be counted. The rule itself is fine",
        "Bir pull request'in check'lerinin ne zaman kırmızı olduğu geçmişte tutulmuyor, bu yüzden sayılamıyor. Otomasyonun kendisinde sorun yok",
      ],
      [
        "The history does not keep when checks of a pull request became red, so this cannot be counted. The automation itself is fine",
        "Bir pull request'in check'lerinin ne zaman kırmızı olduğu geçmişte tutulmuyor, bu yüzden sayılamıyor. Otomasyonun kendisinde sorun yok",
      ],
      ["A rule has 1 to 10 actions", "Bir otomasyonda 1 ile 10 arasında işlem olur"],
      ["An automation has 1 to 10 actions", "Bir otomasyonda 1 ile 10 arasında işlem olur"],
      ["A rule starts at most one agent", "Bir otomasyon en fazla bir agent başlatır"],
      ["An automation starts at most one agent", "Bir otomasyon en fazla bir agent başlatır"],
      [
        "A rule links issues of its own project only",
        "Otomasyon yalnızca kendi projesindeki issue'ları bağlar",
      ],
      [
        "An automation links issues of its own project only",
        "Otomasyon yalnızca kendi projesindeki issue'ları bağlar",
      ],
      [
        "A trial needs the ID of a rule, or trigger and actions",
        "Deneme için kayıtlı bir otomasyon ya da olay ile işlemler gerekli",
      ],
      [
        "A trial needs the ID of an automation, or trigger and actions",
        "Deneme için kayıtlı bir otomasyon ya da olay ile işlemler gerekli",
      ],
      ["A rule needs name, trigger and actions", "Otomasyon için ad, olay ve işlemler gerekli"],
      [
        "An automation needs name, trigger and actions",
        "Otomasyon için ad, olay ve işlemler gerekli",
      ],
    ] as const) {
      expect(translateDetail(detail)).toBe(want);
    }
  });

  it("are translated when they give several reasons", () => {
    setLocale("tr");
    expect(
      translateDetail(
        "Merged, but the issue could not go to Done. Say how it was checked. 2 boxes are still open. The build of #12 failed",
      ),
    ).toBe(
      "Merge edildi, ama issue Done durumuna geçemedi. Nasıl kontrol edildiği yazmıyor. 2 kutu hâlâ açık. #12 için build başarısız oldu",
    );
    expect(translateDetail("1 box is still open. Something new")).toBeUndefined();
  });

  it("translates no-next-event details in Turkish", () => {
    setLocale("tr");
    expect(
      translateDetail("No next event: in progress, last job done (assigned), no open job"),
    ).toBe("Sonraki olay yok: sürüyor, son job bitti (atama), açık job yok");
    expect(
      translateDetail(
        "No next event: in review, pull request #60 open and green, no verdict, no review job",
      ),
    ).toBe(
      "Sonraki olay yok: incelemede, pull request #60 açık ve yeşil, karar yok, review job'ı yok",
    );
    expect(
      translateDetail("No next event: in review, no pull request, no verdict, no review job"),
    ).toBe("Sonraki olay yok: incelemede, pull request yok, karar yok, review job'ı yok");
    expect(
      translateDetail(
        "No next event: in review, pull request #61 open and green, verdict ok, merge wake has no hold and no due time, no merge job",
      ),
    ).toBe(
      "Sonraki olay yok: incelemede, pull request #61 açık ve yeşil, karar: ok, merge uyandırmasında bekletme ve süre yok, merge job'ı yok",
    );
    expect(
      translateDetail(
        "No next event: in review, pull request #62 draft with no checks reported, verdict changes on older head, update merge ended in conflict, no merge job",
      ),
    ).toBe(
      "Sonraki olay yok: incelemede, pull request #62 taslak, check bildirilmedi, eski commit'te karar: değişiklik istiyor, güncelleme merge'i conflict ile bitti, merge job'ı yok",
    );
    expect(translateDetail("No next event: in progress, something new")).toBeUndefined();
  });

  it("translates stalled release details in Turkish", () => {
    setLocale("tr");
    expect(translateDetail("Ready with no tag requested")).toBe("Tag istenmeden hazır");
    expect(
      translateDetail("Open tasks waiting on outside blockers: KUR-1 (blocked by KUR-2)"),
    ).toBe("Dış engelleyicileri bekleyen açık görevler: KUR-1 (engelleyen: KUR-2)");
    expect(
      translateDetail(
        "Open tasks waiting on outside blockers: KUR-1 (blocked by KUR-2, 2 hidden blockers, and 1 more), KUR-3 (blocked by 1 hidden blocker), and 4 more",
      ),
    ).toBe(
      "Dış engelleyicileri bekleyen açık görevler: KUR-1 (engelleyen: KUR-2, 2 gizli engelleyici ve 1 tane daha), KUR-3 (engelleyen: 1 gizli engelleyici) ve 4 tane daha",
    );
    expect(
      translateDetail("Open tasks waiting on outside blockers: KUR-1 (blocked by something new)"),
    ).toBeUndefined();
    expect(
      translateDetail("Open tasks waiting on outside blockers: something new"),
    ).toBeUndefined();
  });

  it("translate new and stored missing fields and sections refusals in Turkish", () => {
    setLocale("tr");
    const cases: [string, string][] = [
      [
        "Missing fields: assignee, priority, due date, start date, estimate, labels. Fill in what is missing on the issue",
        "Eksik alanlar: atanan, öncelik, bitiş tarihi, başlangıç tarihi, tahmin, label'lar. Eksik olanları issue'da doldur",
      ],
      [
        "Missing fields: Changed, due date. Fill in what is missing on the issue",
        "Eksik alanlar: Changed, bitiş tarihi. Eksik olanları issue'da doldur",
      ],
      [
        "Missing sections: Name, 1. Steps. Fill in what is missing on the issue",
        "Eksik bölümler: Name, 1. Steps. Eksik olanları issue'da doldur",
      ],
      [
        "Action 1: Missing sections: Steps. Missing fields: start date, due date. Fill in what is missing on the issue",
        "1. işlem: Eksik bölümler: Steps. Eksik alanlar: başlangıç tarihi, bitiş tarihi. Eksik olanları issue'da doldur",
      ],
      [
        "5 runs in a row failed (last: Action 1: Missing fields: due date. Fill in what is missing on the issue)",
        "Üst üste 5 çalışma başarısız oldu (son: 1. işlem: Eksik alanlar: bitiş tarihi. Eksik olanları issue'da doldur)",
      ],
      [
        "5 runs in a row failed (last: Action 1: Missing sections: Steps. Missing fields: start date, due date. Give start_date and due_date in the same call: the day the work began, the day it was due, or today)",
        "Üst üste 5 çalışma başarısız oldu (son: 1. işlem: Eksik bölümler: Steps. Eksik alanlar: başlangıç tarihi, bitiş tarihi. Aynı çağrıda başlangıç tarihi ve bitiş tarihi ver: işin başladığı gün, bitmesi gereken gün ya da bugün)",
      ],
      [
        "Action 1: Missing fields: due date. Give due_date in the same call: today plus an honest estimate",
        "1. işlem: Eksik alanlar: bitiş tarihi. Aynı çağrıda bitiş tarihi ver: bugün artı gerçekçi bir tahmin",
      ],
      [
        "Action 1: Missing fields: start date. Give start_date in the same call: the day the work began",
        "1. işlem: Eksik alanlar: başlangıç tarihi. Aynı çağrıda başlangıç tarihi ver: işin başladığı gün",
      ],
      [
        "Action 1: Missing fields: due date. Give due_date in the same call: the day it was due, or today",
        "1. işlem: Eksik alanlar: bitiş tarihi. Aynı çağrıda bitiş tarihi ver: bitmesi gereken gün ya da bugün",
      ],
      ["Missing fields: priority", "Eksik alanlar: öncelik"],
      ["Missing sections: Steps", "Eksik bölümler: Steps"],
      [
        "Missing sections: Steps. Missing fields: priority",
        "Eksik bölümler: Steps. Eksik alanlar: öncelik",
      ],
      [
        "Missing fields: Cost $$, A $& B, X $' Y. Fill in what is missing on the issue",
        "Eksik alanlar: Cost $$, A $& B, X $' Y. Eksik olanları issue'da doldur",
      ],
      [
        "Missing sections: Cost $$, A $& B, X $' Y. Fill in what is missing on the issue",
        "Eksik bölümler: Cost $$, A $& B, X $' Y. Eksik olanları issue'da doldur",
      ],
      [
        "Action 1: Missing fields: Cost $$. Fill in what is missing on the issue",
        "1. işlem: Eksik alanlar: Cost $$. Eksik olanları issue'da doldur",
      ],
      [
        "5 runs in a row failed (last: Action 1: Missing sections: A $& B. Fill in what is missing on the issue)",
        "Üst üste 5 çalışma başarısız oldu (son: 1. işlem: Eksik bölümler: A $& B. Eksik olanları issue'da doldur)",
      ],
    ];
    for (const [detail, want] of cases) {
      expect(translateDetail(detail)).toBe(want);
    }
    expect(
      translateDetail("Missing sections: Steps. Give due_date in the same call: something new"),
    ).toBeUndefined();
    expect(
      translateDetail("Missing fields: priority. Give due_date in the same call: something new"),
    ).toBeUndefined();
  });

  it("name the field with a value of the wrong kind", () => {
    setLocale("tr");
    for (const [detail, text] of [
      ["body.title: expected string", "Başlık: metin olmalı"],
      [
        "body.due_date: expected string; body.title: expected string",
        "Bitiş tarihi: metin olmalı; Başlık: metin olmalı",
      ],
      ["body.change.label_ids[0]: expected string", "label_ids: metin olmalı"],
      ["body[0].to_status_id: expected string", "to_status_id: metin olmalı"],
      ["query.limit: expected number <= 5000", "limit: en fazla 5000 olmalı"],
      [
        'body.priority: expected value to be one of "none, low"',
        "Öncelik: şunlardan biri olmalı: none, low",
      ],
      ["body: expected required property name to be present", "Ad: gerekli"],
      ["body.nope: unexpected property", "nope: tanınmayan alan"],
      ["body.from: something new", "from: geçerli değil"],
      [
        "body: json: cannot unmarshal number 1e999 into Go struct field .estimate of type float64",
        "Tahmin: geçerli değil",
      ],
    ] as const) {
      expect(translateDetail(detail)).toBe(text);
    }
    expect(translateDetail("body: unexpected end of JSON input")).toBeUndefined();
  });

  it("all have a Turkish text", () => {
    setLocale("tr");
    const missing: string[] = [];
    let count = 0;
    for (const source of Object.values(sources)) {
      for (const [, written = ""] of source.matchAll(/ invalid\((.*"[^"\n]*".*)\)$/gm)) {
        const argument = written.replaceAll("\\n", "\n");
        // Whatever stands between the texts is a name or a value.
        const format = /^fmt\.Sprintf\("([^"]*)"/.exec(argument)?.[1];
        const detail =
          format?.replace(/%[a-z]/g, "Xyz") ??
          argument.replace(/"([^"]*)"|[^"]+/g, (_, text?: string) => text ?? "Xyz");
        count++;
        if (translateDetail(detail) === undefined) missing.push(detail);
      }
    }
    expect(missing).toEqual([]);
    expect(count).toBeGreaterThan(100);
  });

  it("translates all Jira dry-run and report details into Turkish", () => {
    setLocale("tr");
    const missing: string[] = [];
    let count = 0;
    const files = [
      "../../../internal/service/jira_import.go",
      "../../../internal/service/jira_run.go",
    ];
    for (const key of files) {
      const source = sources[key] ?? "";
      for (const [, expr = ""] of source.matchAll(
        /(?:addLeft|addDiff)\([^,]+,\s*[^,]+,\s*((?:"[^"\n]*"|`[^`\n]*`)(?:[^)\n]*)?)\)/g,
      )) {
        const detail = expr
          .replace(
            /"([^"]*)"|`([^`]*)`|[^"`]+/g,
            (_, dq?: string, bt?: string) => dq ?? bt ?? "Xyz",
          )
          .replace(/\\"/g, '"');
        count++;
        if (translateDetail(detail) === undefined) missing.push(detail);
      }
      for (const [, expr = ""] of source.matchAll(/Detail:\s*((?:"[^"\n]*"|`[^`\n]*`)[^\n]*)/g)) {
        const trimmed = expr
          .trim()
          .replace(/[}),;\s]+$/, "")
          .trim();
        if (trimmed.startsWith("fmt.Sprintf(")) {
          const fmtStr = /^fmt\.Sprintf\("((?:\\.|[^"])*)"/.exec(trimmed)?.[1];
          if (!fmtStr) continue;
          const detail = fmtStr.replace(/\\"/g, '"').replace(/%[qsvdx]/g, "Xyz");
          count++;
          if (translateDetail(detail) === undefined) missing.push(detail);
          continue;
        }
        const detail = trimmed
          .replace(
            /"((?:\\.|[^"])*)"|`([^`]*)`|[^"`]+/g,
            (_, dq?: string, bt?: string) => dq ?? bt ?? "Xyz",
          )
          .replace(/\\"/g, '"');
        count++;
        if (translateDetail(detail) === undefined) missing.push(detail);
      }
    }
    expect(missing).toEqual([]);
    expect(count).toBeGreaterThan(60);
  });
});
