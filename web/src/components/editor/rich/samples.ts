/** Texts that must stay as they are, byte for byte, when they are only opened. For tests. */
export const samples: Record<string, string> = {
  empty: "",
  "only white space": "\n  \n\n",
  "no line at the end": "Text",
  "many empty lines": "\n\nOne\n\n\n\nTwo\n\n\n",
  "Windows lines": "# Title\r\n\r\nText\r\nmore\r\n\r\n- [ ] a\r\n- [x] b\r\n",
  "Windows lines in callouts and folded parts":
    "> [!NOTE]\r\n> Text\r\n\r\n<details>\r\n<summary>More</summary>\r\n\r\nText\r\n\r\n</details>\r\n",
  "spaces at the end": "One  \ntwo\\\nthree   \n\nFour \n",
  tabs: "-\ta\n\n\t- b\n\n>\tquote\n\n\tcode\n",
  headings: "Title\n===\n\nSecond\n---\n\n# With end ##\n\n#   Spaces\n\n###### Six\n\n#\n\n##  \n",
  "heading marks that are none": "#tag\n\n####### seven\n\n\\# no\n",
  marks: "**a** __b__ *c* _d_ ~~e~~ ~f~ ***g*** <u>h</u> `i` ``j ` k``\n",
  escapes: "1\\. a \\* b &amp; c &nbsp; d &copy; \\[x\\] &unknown; < > \\\\\n",
  links: "[a](/p/abc#the-part) [b](<x y> 'title') <https://example.com> https://example.com/a_b.\n",
  "reference links": '[a][1] and [1]\n\n[1]: https://example.com "Title"\n[2]: /p/abc\n',
  images: '![a](/api/v1/files/x#width=320 "t") ![](y.png)\n\n[![a](b.png)](c)\n',
  mentions: "[@Nerissa Vell](/u/abc) and NOVA-12, not NOVA-12-rc\n",
  "lists with other signs": "* a\n* b\n\n+ c\n\n1) d\n2) e\n\n7. f\n8. g\n",
  "loose lists": "- a\n\n- b\n\n  c\n\n- d\n",
  "lists with wide room": "-   a\n    - b\n\n10.  c\n     d\n",
  "lazy lines": "- a\nb\n\n> c\nd\n",
  "two lists beside each other": "- a\n- b\n\n\n* c\n* d\n",
  "empty items": "-\n- a\n-\n\n1.\n",
  boxes: "- [ ] a\n- [x] b\n- [X] c\n- d\n* [ ] e\n\n1. [ ] f\n   - [x] g\n",
  "almost boxes": "- [] a\n- [y] b\n- [ ]c\n- \\[ ] d\n- [ ]\n",
  "boxes with odd room": "-   [ ]  a\n\n  - [x]   b\n\n> * [ ] c\n>    * [x] d\n",
  quotes: "> a\n> b\n>\n> c\n\n>d\n>> e\n",
  "quote without a space": ">a\n>b\n",
  code: "```ts\nconst a = 1;\n```\n\n~~~\n```\n~~~\n\n    indented\n\n````md\n```\n````\n",
  "open code": "Text\n\n```\nno end\n",
  "a callout in code":
    "```md\n> [!NOTE]\n> a\n\n<details>\n<summary>b</summary>\n\nc\n\n</details>\n```\n",
  rules: "a\n\n---\n\n***\n\n_ _ _\n",
  tables: "| a | b |\n|:--|--:|\n| 1 | 2 \\| 3 |\n| x |\n\nc|d\n-|-\n1|2\n",
  diagrams: "```mermaid\ngraph TD\n  A --> B\n```\n",
  html: '<div align="center">\n  <b>x</b>\n</div>\n\n<!-- note -->\n\na <br> b <kbd>c</kbd>\n',
  "every callout":
    "> [!NOTE]\n> a\n\n> [!TIP]\n> b\n\n> [!IMPORTANT]\n> c\n\n> [!WARNING]\n> d\n\n> [!CAUTION]\n> e\n",
  "callouts in other forms":
    "> [!note]\n> a\n\n>[!Tip]\n>b\n\n> [!WARNING]  \n> c\n>\n> - [ ] d\n\n> [!NOTE]\nlazy\n",
  "callouts with nothing more": "> [!NOTE]\n\n> [!TIP]\n>\n\nText\n",
  "callouts with an empty line first": "> [!NOTE]\n>\n> a\n",
  "callouts beside each other": "> [!NOTE]\n> a\n\n\n> [!NOTE]\n> b\n",
  "a callout with all kinds of blocks":
    "> [!IMPORTANT]\n> ## Title\n>\n> 1. a\n> 2. b\n>\n> ```sh\n> run\n> ```\n>\n> > quote\n>\n> | a |\n> |---|\n> | b |\n",
  "almost callouts":
    "> [!NOTE] text\n\n> [!OTHER]\n> a\n\n> \\[!NOTE]\n> b\n\n> [NOTE]\n> c\n\n[!NOTE]\n\n> a\n> [!NOTE]\n",
  "callouts where there are none": "- > [!NOTE]\n  > a\n\n> > [!NOTE]\n> > b\n",
  "folded parts":
    "<details>\n<summary>More</summary>\n\nText\n\n</details>\n\n<details open>\n<summary>Open &amp; so on</summary>\n\n## Title\n\n- [ ] a\n\n</details>\n",
  "folded parts with nothing":
    "<details>\n<summary></summary>\n\n</details>\n\n<details>\n<summary>a</summary>\n\n\n</details>\n",
  "folded parts with more room":
    "<details>\n<summary>  a  b </summary>\n\n\nText\n\n\n</details>\n\nAfter\n",
  "folded parts with callouts and code":
    "<details>\n<summary>a</summary>\n\n> [!TIP]\n> b\n\n```html\n</details>\n```\n\n</details>\n",
  "almost folded parts":
    '<details><summary>a</summary>\n\nb\n\n</details>\n\n<details class="x">\n<summary>a</summary>\n\nb\n\n</details>\n\n<details>\n<summary><b>a</b></summary>\n\nb\n\n</details>\n',
  "folded parts without an empty line": "<details>\n<summary>a</summary>\nb\n</details>\n",
  "folded parts in each other":
    "<details>\n<summary>a</summary>\n\n<details>\n<summary>b</summary>\n\nc\n\n</details>\n\n</details>\n",
  "a folded part without an end": "<details>\n<summary>a</summary>\n\nb\n",
  "a folded part in a list or quote":
    "- <details>\n  <summary>a</summary>\n\n  b\n\n  </details>\n\n> <details>\n> <summary>a</summary>\n>\n> b\n>\n> </details>\n",
};
