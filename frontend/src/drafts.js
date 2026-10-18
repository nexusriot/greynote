// Unsaved editor drafts, kept in localStorage so an accidental tab close does
// not lose what was typed.
//
// Two things here are easy to get wrong and are the reason this is its own
// module with its own tests.
//
// The key carries the account. localStorage belongs to the origin, not to the
// session, so a key of just the note id means the draft one person left on note
// 7 is offered to whoever signs in next and opens *their* note 7 — a different
// note with the same number.
//
// And whether a draft is worth restoring is answered by what the editor was
// working from, not by when the draft was written. Comparing a stamp the
// browser wrote against one the server wrote asks whose clock is further ahead:
// a laptop a few minutes slow silently loses every draft it takes.

const PREFIX = "greynote-draft-";

/** The storage key for one account's draft of one note. */
export function draftKey(userId, noteId) {
    return `${PREFIX}${userId ?? "anon"}-${noteId}`;
}

// localStorage throws in a private window, with site data blocked, and in a few
// embedded browsers. A draft is a convenience; failing to store one is never
// worth taking the editor down for.
function storage() {
    try {
        return typeof localStorage === "undefined" ? null : localStorage;
    } catch {
        return null;
    }
}

/**
 * Saves the draft of a note.
 *
 * @param {string|number} userId   the signed-in account
 * @param {string|number} noteId
 * @param {{title: string, content: string, tags: string}} draft
 * @param {string} baseUpdatedAt   the server version the editor was working from
 */
export function writeDraft(userId, noteId, draft, baseUpdatedAt) {
    const store = storage();
    if (!store) return false;
    try {
        store.setItem(draftKey(userId, noteId), JSON.stringify({
            title: draft.title ?? "",
            content: draft.content ?? "",
            tags: draft.tags ?? "",
            baseUpdatedAt: baseUpdatedAt ?? "",
        }));
        return true;
    } catch {
        // Out of quota, most likely. Nothing to do but carry on.
        return false;
    }
}

/** Reads a draft back, or null when there is none to read. */
export function readDraft(userId, noteId) {
    const store = storage();
    if (!store) return null;
    try {
        const raw = store.getItem(draftKey(userId, noteId));
        if (!raw) return null;
        const draft = JSON.parse(raw);
        if (!draft || typeof draft !== "object") return null;
        return {
            title: draft.title ?? "",
            content: draft.content ?? "",
            tags: draft.tags ?? "",
            // Drafts written before the base version was recorded have none.
            baseUpdatedAt: typeof draft.baseUpdatedAt === "string" ? draft.baseUpdatedAt : "",
        };
    } catch {
        return null;
    }
}

export function clearDraft(userId, noteId) {
    const store = storage();
    if (!store) return;
    try {
        store.removeItem(draftKey(userId, noteId));
    } catch {
        // ignore
    }
}

/**
 * Removes every draft this app has stored, whichever account wrote it.
 *
 * Called on sign-out: that is the moment the browser may be handed to someone
 * else, and it is the only chance to clear drafts belonging to accounts that
 * will not sign in again. It also sweeps keys left by older versions, which
 * were not namespaced at all.
 */
export function clearAllDrafts() {
    const store = storage();
    if (!store) return;
    try {
        const keys = [];
        for (let i = 0; i < store.length; i++) {
            const key = store.key(i);
            if (key && key.startsWith(PREFIX)) keys.push(key);
        }
        keys.forEach(key => store.removeItem(key));
    } catch {
        // ignore
    }
}

/**
 * Decides what to do with a stored draft when a note is opened.
 *
 * - `"none"`     — nothing stored, or nothing in it the note does not already say
 * - `"restore"`  — unsaved work taken from the note as it still stands
 * - `"diverged"` — unsaved work, but the note has changed elsewhere since
 *
 * A diverged draft is still the user's typing and is still offered; restoring
 * one keeps the version it was based on, so the first save meets the ordinary
 * 409 and the conflict panel, rather than quietly overwriting whatever the
 * other device wrote.
 *
 * @param {{title: string, content: string, tags: string, baseUpdatedAt: string}|null} draft
 * @param {{title: string, content: string, tags: string, updatedAt: string}} note
 */
export function draftStatus(draft, note) {
    if (!draft || !note) return "none";

    const unchanged =
        (draft.title ?? "") === (note.title ?? "") &&
        (draft.content ?? "") === (note.content ?? "") &&
        (draft.tags ?? "") === (note.tags ?? "");
    if (unchanged) return "none";

    // No recorded base: a draft from an older build, or one taken before the
    // note had been saved once. Treat it as unsaved work against this version
    // rather than throwing it away.
    if (!draft.baseUpdatedAt) return "restore";

    return draft.baseUpdatedAt === note.updatedAt ? "restore" : "diverged";
}
