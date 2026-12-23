import type { timeline as english } from "../en/timeline";
import type { Translation } from "../types";

export const timeline: Translation<typeof english> = {
  "timeline.zoom": "Yakınlaştırma",
  "timeline.weeks": "Hafta",
  "timeline.months": "Ay",
  "timeline.quarters": "Çeyrek",
  "timeline.quarterName": "{year} Ç{quarter}",
  "timeline.time": "Gösterilen zaman",
  "timeline.earlier": "Daha önce",
  "timeline.later": "Daha sonra",
  "timeline.count": "{count} issue",
  "timeline.names": "Başlıkların genişliği",
  "timeline.links": "Engel çizgilerini hep göster",
  "timeline.undated": "Tarihsiz",
  "timeline.hint": "Tarih vermek için issue'nun yanındaki günlere tıkla.",
  "timeline.bar": "{key} {title}, {dates}",
  "timeline.days": "{count} gün",
  "timeline.find": "{key} tarihlerine git",
  "timeline.children": "{key} altındaki issue'lar",
  "timeline.introTitle": "Henüz hiçbir issue'nun tarihi yok",
  "timeline.introPointer":
    "Bir issue'nun yanındaki günlere tıkla ya da iş ne kadar sürecekse o uzunlukta bir çubuk çiz. Değiştirmek için uçlarından çek.",
  "timeline.introTouch": "Başlangıç ve bitiş tarihi vermek için issue'nun yanındaki günlere dokun.",
  "timeline.introReader": "Issue'lar burada başlangıç tarihinden bitiş tarihine kadar görünür.",
  "timeline.emptyTitle": "Zaman çizelgesinde bir şey yok",
  "timeline.emptyDescription":
    "Her açık issue'nun burada bir satırı, başlangıcından bitişine kadar da bir çubuğu olur.",
};
