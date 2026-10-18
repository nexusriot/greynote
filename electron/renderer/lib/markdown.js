import { marked } from "marked";
import DOMPurify from "dompurify";
import { renderWikiLinks } from "../../../frontend/src/wikilinks.js";

// The pure markdown helpers are shared with the web client rather than copied:
// same rules for [[wiki links]], task toggling and outlines in both apps.
export { extractHeadings, taskStats, toggleTaskAtLine } from "../../../frontend/src/markdown.js";
export { collapseUnchanged, diffLines, diffStats } from "../../../frontend/src/diff.js";

marked.setOptions({ gfm: true, breaks: false });

/**
 * The href prefix wiki links are rendered with.
 *
 * It is a fragment, not a scheme of its own: DOMPurify only keeps hrefs whose
 * scheme is on its allow-list, so a "gn://note/7" href was stripped from the
 * sanitised HTML and the link arrived in the preview with nothing to click.
 * A fragment is always allowed, and a click that somehow escapes the handler
 * moves the hash rather than leaving the app.
 */
const WIKI_PREFIX = "#gn/";

/** The href a resolved wiki link points at. */
export function wikiNoteHref(id) {
    return `${WIKI_PREFIX}note/${id}`;
}

/** The href a wiki link to a note that does not exist yet points at. */
export function wikiNewHref(title) {
    return `${WIKI_PREFIX}new/${encodeURIComponent(title)}`;
}

/**
 * What the preview should do when a link is clicked.
 *
 * Deliberately a total function with an "ignore" default rather than a chain of
 * `if` branches: an href that matches none of the known shapes used to keep the
 * browser's own behaviour, which in an Electron window means navigating the app
 * away from itself — taking the unsaved note with it and handing whatever loads
 * next the preload bridge.
 *
 * @param {string} href
 * @returns {{kind: "note"|"new"|"external"|"anchor"|"ignore", value?: string|number}}
 */
export function linkAction(href) {
    const raw = String(href ?? "").trim();
    if (!raw) return { kind: "ignore" };

    if (raw.startsWith(`${WIKI_PREFIX}note/`)) {
        const id = Number(raw.slice(`${WIKI_PREFIX}note/`.length));
        return Number.isInteger(id) && id > 0 ? { kind: "note", value: id } : { kind: "ignore" };
    }
    if (raw.startsWith(`${WIKI_PREFIX}new/`)) {
        let title = raw.slice(`${WIKI_PREFIX}new/`.length);
        try {
            title = decodeURIComponent(title);
        } catch {
            // A malformed escape is not worth losing the click over.
        }
        return { kind: "new", value: title };
    }
    // An in-page jump to a heading is the one default action worth keeping.
    if (raw.startsWith("#")) return { kind: "anchor" };
    if (/^https?:\/\//i.test(raw)) return { kind: "external", value: raw };
    return { kind: "ignore" };
}

/**
 * Renders note markdown to sanitised HTML.
 *
 * Note bodies are user content that may have come from a shared server, so the
 * output is always run through DOMPurify — the renderer has no network access,
 * but an injected script would still run inside the page.
 *
 * @param {string} markdown
 * @param {(title: string) => string|null} [wikiHref] resolves [[links]]
 */
export function renderMarkdown(markdown, wikiHref) {
    const source = wikiHref ? renderWikiLinks(markdown || "", wikiHref) : (markdown || "");
    const html = marked.parse(source);

    return DOMPurify.sanitize(html, {
        ADD_ATTR: ["target", "data-line", "data-wiki"],
        FORBID_TAGS: ["style", "iframe", "form", "object", "embed"],
    });
}

/**
 * Task checkboxes need to know which source line they came from. marked emits
 * them without that information, so they are numbered in document order and
 * matched against the task lines of the source.
 */
export function taskLineNumbers(markdown) {
    const lines = (markdown || "").split("\n");
    const out = [];
    lines.forEach((line, index) => {
        if (/^\s*(?:[-*+]|\d+[.)])\s+\[[ xX]\]/.test(line)) out.push(index + 1);
    });
    return out;
}
