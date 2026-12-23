import { initPrint } from "./print";

const table = (first: string) =>
  `<div class="rich-text"><div class="tableWrapper"><table><tbody><tr>${first}</tr><tr><td>one</td></tr></tbody></table></div></div>`;

describe("initPrint", () => {
  initPrint();

  it("gives a table a head for the time of printing, and leaves the one of the editor alone", () => {
    document.body.innerHTML = table("<th>Name</th>");
    const before = document.body.innerHTML;
    window.dispatchEvent(new Event("beforeprint"));
    window.dispatchEvent(new Event("beforeprint"));
    const tables = document.querySelectorAll("table");
    expect(tables).toHaveLength(2);
    expect(tables[0]?.querySelector("thead")).toBeNull();
    expect(tables[1]?.querySelector("thead")).toHaveTextContent("Name");
    expect(tables[1]?.querySelector("tbody")).toHaveTextContent(/^one$/);
    window.dispatchEvent(new Event("afterprint"));
    expect(document.body.innerHTML).toBe(before);
  });

  it("leaves a table without a head as it is", () => {
    document.body.innerHTML = table("<td>Name</td>");
    window.dispatchEvent(new Event("beforeprint"));
    expect(document.querySelectorAll("table")).toHaveLength(1);
  });
});
