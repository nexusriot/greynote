// @vitest-environment jsdom
import { describe, expect, it } from "vitest";
import { linkAction, renderMarkdown, wikiNewHref, wikiNoteHref } from "../renderer/lib/markdown.js";

/**
 * The preview renders wiki links by giving them an href the click handler then
 * looks for. A scheme of its own ("gn://note/7") did not survive DOMPurify,
 * which keeps only hrefs whose scheme it knows — so every wiki link reached the
 * preview as plain text with nothing to click.
 */
describe("wiki links in rendered markdown", () => {
    const resolve = title => (title === "Known" ? wikiNoteHref(7) : wikiNewHref(title));

    it("keeps the href of a resolved link", () => {
        const html = renderMarkdown("See [[Known]].", resolve);
        expect(html).toContain(`href="${wikiNoteHref(7)}"`);
    });

    it("keeps the href of a link to a note that does not exist yet", () => {
        const html = renderMarkdown("See [[Not yet]].", resolve);
        expect(html).toContain(`href="${wikiNewHref("Not yet")}"`);
    });

    it("still strips a script", () => {
        expect(renderMarkdown("<script>alert(1)</script>")).not.toContain("<script");
    });
});

describe("linkAction", () => {
    it("routes a resolved wiki link to the note", () => {
        expect(linkAction(wikiNoteHref(42))).toEqual({ kind: "note", value: 42 });
    });

    it("routes an unresolved wiki link to note creation, decoded", () => {
        expect(linkAction(wikiNewHref("Tom & Jerry"))).toEqual({ kind: "new", value: "Tom & Jerry" });
    });

    it("sends http and https to the external browser", () => {
        expect(linkAction("https://example.com/x")).toEqual({ kind: "external", value: "https://example.com/x" });
        expect(linkAction("HTTP://example.com")).toEqual({ kind: "external", value: "HTTP://example.com" });
    });

    it("leaves a heading anchor to the browser", () => {
        expect(linkAction("#some-heading").kind).toBe("anchor");
    });

    /**
     * The ones that matter: DOMPurify keeps all of these, none is http(s), and
     * the browser's default action for them in an Electron window navigates the
     * app away from itself.
     */
    it.each([
        "//evil.example/pwn",
        "evil.html",
        "../../elsewhere.html",
        "ftp://host/file",
        "mailto:someone@example.com",
        "tel:+100",
        " ",
        "",
    ])("refuses to act on %j", href => {
        expect(linkAction(href).kind).toBe("ignore");
    });

    it.each(["#gn/note/not-a-number", "#gn/note/", "#gn/note/-3", "#gn/note/7.5"])(
        "refuses the wiki href %j",
        href => {
            expect(linkAction(href).kind).toBe("ignore");
        },
    );
});
