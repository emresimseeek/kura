import type { timeline as english } from "../en/timeline";
import type { Translation } from "../types";

export const timeline: Translation<typeof english> = {
  "timeline.zoom": "Yakınlaştırma",
  "timeline.by.days": "Gün",
  "timeline.by.weeks": "Hafta",
  "timeline.by.months": "Ay",
  "timeline.thisWeek": "Bu hafta",
  "timeline.weekFrom": "{day} haftası",
  "timeline.quarterName": "{year} Ç{quarter}",
  "timeline.time": "Gösterilen zaman",
  "timeline.earlier": "Daha önce",
  "timeline.later": "Daha sonra",
  "timeline.count": "{count} issue",
  "timeline.next": "Sıradakine git",
  "timeline.noEpic": "Epic'i olmayanlar",
  "timeline.all": "Bütün issue'lar",
  "timeline.names": "Başlıkların genişliği",
  "timeline.everyRow": "Her issue ayrı satırda",
  "timeline.finishedEpics": "Biten epic'leri göster",
  "timeline.links": "Engel çizgilerini hep göster",
  "timeline.undated": "Tarihsiz",
  "timeline.hint": "Tarih vermek için issue'nun yanındaki günlere tıkla.",
  "timeline.bar": "{key} {title}, {dates}",
  "timeline.days": "{count} gün",
  "timeline.find": "{key} tarihlerine git",
  "timeline.children": "{key} altındaki issue'lar",
  "timeline.childrenOf": "{title} içindeki issue'lar",
  "timeline.introTitle": "Henüz hiçbir issue'nun tarihi yok",
  "timeline.introPointer":
    "Bir issue'nun yanındaki günlere tıkla ya da iş ne kadar sürecekse o uzunlukta bir çubuk çiz. Değiştirmek için uçlarından çek.",
  "timeline.introTouch": "Başlangıç ve bitiş tarihi vermek için issue'nun yanındaki günlere dokun.",
  "timeline.introReader": "Planlanan issue'lar burada bitiş tarihlerinde sayı olarak görünür.",
  "timeline.emptyTitle": "Zaman çizelgesinde bir şey yok",
  "timeline.emptyDescription":
    "Biten ve planlanan issue'lar burada her epic ve gün için sayı olarak görünür. Süren, bekleyen ya da geciken işin kendi satırı olur.",
};
