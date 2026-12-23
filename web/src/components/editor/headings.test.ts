import { vi } from "vitest";
import { showHeading } from "./headings";

/** Tells of a new height when the test says so. */
class Sizes {
  static all = new Set<Sizes>();
  readonly tell: () => void;
  constructor(tell: () => void) {
    this.tell = tell;
  }
  observe() {
    Sizes.all.add(this);
  }
  disconnect() {
    Sizes.all.delete(this);
  }
}
const grow = () => {
  for (const one of [...Sizes.all]) one.tell();
};

let shown: string[];
let text: HTMLElement;

beforeEach(() => {
  shown = [];
  Sizes.all.clear();
  vi.stubGlobal("ResizeObserver", Sizes);
  vi.spyOn(Element.prototype, "scrollIntoView").mockImplementation(function (this: Element) {
    shown.push(this.textContent);
  });
  document.body.innerHTML =
    "<main><div><div class='rich-text'><h2 data-level='1'>One</h2><h2 data-level='1'>Two</h2></div></div></main>";
  text = document.querySelector("main > div") as HTMLElement;
});
afterEach(() => vi.restoreAllMocks());

it("keeps a heading in place while the page still grows, until the person does something", () => {
  showHeading(text, 1);
  grow();
  grow();
  expect(shown).toEqual(["Two", "Two", "Two"]);

  window.dispatchEvent(new Event("wheel"));
  grow();
  expect(shown).toHaveLength(3);
});

it("lets go of the one before, and of a page that is gone", () => {
  showHeading(text, 1);
  showHeading(text, 0);
  grow();
  expect(shown).toEqual(["Two", "One", "One"]);

  document.body.replaceChildren();
  grow();
  expect(shown).toHaveLength(3);
  expect(Sizes.all.size).toBe(0);
});
