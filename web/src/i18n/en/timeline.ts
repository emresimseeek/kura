/** The texts of the timeline, a part of those of planning. */
export const timeline = {
  "timeline.zoom": "Zoom",
  "timeline.weeks": "Weeks",
  "timeline.months": "Months",
  "timeline.quarters": "Quarters",
  "timeline.quarterName": "Q{quarter} {year}",
  "timeline.time": "Time shown",
  "timeline.earlier": "Earlier",
  "timeline.later": "Later",
  "timeline.count": { one: "{count} issue", other: "{count} issues" },
  "timeline.names": "Width of the titles",
  "timeline.links": "Always show blocking lines",
  "timeline.undated": "No date",
  "timeline.hint": "Click the days beside an issue to set its dates.",
  "timeline.bar": "{key} {title}, {dates}",
  "timeline.days": { one: "{count} day", other: "{count} days" },
  "timeline.find": "Go to the dates of {key}",
  "timeline.children": "Issues below {key}",
  "timeline.introTitle": "No issue has a date yet",
  "timeline.introPointer":
    "Point at the days beside an issue and click, or draw a bar as long as the work takes. Pull its ends to change it.",
  "timeline.introTouch": "Tap the days beside an issue to set its start and due date.",
  "timeline.introReader": "An issue stands here from its start date to its due date.",
  "timeline.emptyTitle": "Nothing on the timeline",
  "timeline.emptyDescription":
    "Every open issue has a row here, and a bar from its start date to its due date.",
} as const;
