import { afterEach, beforeEach, describe, expect, it } from "vitest";
import {
    clearAllDrafts,
    clearDraft,
    draftKey,
    draftStatus,
    readDraft,
    writeDraft,
} from "./drafts";

// A stand-in for the browser's store. The module reads the global when it is
// called, so installing one here is enough; there is no DOM in these tests.
function fakeStorage(initial = {}) {
    const data = new Map(Object.entries(initial));
    return {
        get length() { return data.size; },
        key: i => [...data.keys()][i] ?? null,
        getItem: k => (data.has(k) ? data.get(k) : null),
        setItem: (k, v) => { data.set(k, String(v)); },
        removeItem: k => { data.delete(k); },
        _data: data,
    };
}

beforeEach(() => { globalThis.localStorage = fakeStorage(); });
afterEach(() => { delete globalThis.localStorage; });

describe("draftKey", () => {
    it("carries the account", () => {
        expect(draftKey(3, 7)).toBe("greynote-draft-3-7");
        expect(draftKey(4, 7)).not.toBe(draftKey(3, 7));
    });

    it("has a name for a draft taken with no account", () => {
        expect(draftKey(undefined, 7)).toBe("greynote-draft-anon-7");
    });
});

describe("drafts are per account", () => {
    /**
     * localStorage belongs to the origin, not to the session. Keyed on the note
     * id alone, the draft one person left on note 7 was offered to whoever
     * signed in next and opened *their* note 7 — a different note entirely.
     */
    it("does not hand one account's draft to another", () => {
        writeDraft(3, 7, { title: "Mine", content: "private", tags: "" }, "v1");

        expect(readDraft(4, 7)).toBeNull();
        expect(readDraft(3, 7).content).toBe("private");
    });

    it("clears only the account's own draft", () => {
        writeDraft(3, 7, { title: "A", content: "a", tags: "" }, "v1");
        writeDraft(4, 7, { title: "B", content: "b", tags: "" }, "v1");

        clearDraft(3, 7);

        expect(readDraft(3, 7)).toBeNull();
        expect(readDraft(4, 7).content).toBe("b");
    });
});

describe("writeDraft / readDraft", () => {
    it("round-trips the fields and the base version", () => {
        writeDraft(1, 2, { title: "T", content: "C", tags: "a,b" }, "v9");
        expect(readDraft(1, 2)).toEqual({
            title: "T", content: "C", tags: "a,b", baseUpdatedAt: "v9",
        });
    });

    it("fills in missing fields rather than returning undefined", () => {
        writeDraft(1, 2, {}, undefined);
        expect(readDraft(1, 2)).toEqual({
            title: "", content: "", tags: "", baseUpdatedAt: "",
        });
    });

    it("returns null for stored junk", () => {
        localStorage.setItem(draftKey(1, 2), "{not json");
        expect(readDraft(1, 2)).toBeNull();
    });

    it("survives a store that refuses to write", () => {
        globalThis.localStorage = {
            get length() { throw new Error("blocked"); },
            key() { throw new Error("blocked"); },
            getItem() { throw new Error("blocked"); },
            setItem() { throw new Error("blocked"); },
            removeItem() { throw new Error("blocked"); },
        };
        expect(writeDraft(1, 2, { title: "T", content: "C", tags: "" }, "v1")).toBe(false);
        expect(readDraft(1, 2)).toBeNull();
        expect(() => clearDraft(1, 2)).not.toThrow();
        expect(() => clearAllDrafts()).not.toThrow();
    });

    it("does nothing at all when there is no store", () => {
        delete globalThis.localStorage;
        expect(writeDraft(1, 2, { title: "T", content: "C", tags: "" }, "v1")).toBe(false);
        expect(readDraft(1, 2)).toBeNull();
    });
});

describe("clearAllDrafts", () => {
    it("takes every account's drafts and leaves everything else", () => {
        writeDraft(3, 7, { title: "A", content: "a", tags: "" }, "v1");
        writeDraft(4, 9, { title: "B", content: "b", tags: "" }, "v1");
        // A key from before drafts were namespaced.
        localStorage.setItem("greynote-draft-7", JSON.stringify({ title: "old" }));
        localStorage.setItem("greynote-theme", "dark");

        clearAllDrafts();

        expect(readDraft(3, 7)).toBeNull();
        expect(readDraft(4, 9)).toBeNull();
        expect(localStorage.getItem("greynote-draft-7")).toBeNull();
        expect(localStorage.getItem("greynote-theme")).toBe("dark");
    });
});

describe("draftStatus", () => {
    const note = { title: "T", content: "C", tags: "a", updatedAt: "v2" };

    it("has nothing to say without a draft", () => {
        expect(draftStatus(null, note)).toBe("none");
    });

    it("ignores a draft the note already says", () => {
        expect(draftStatus({ ...note, baseUpdatedAt: "v2" }, note)).toBe("none");
    });

    it("restores a draft taken from the note as it stands", () => {
        expect(draftStatus(
            { title: "T", content: "edited", tags: "a", baseUpdatedAt: "v2" }, note,
        )).toBe("restore");
    });

    it("flags a draft taken before the note changed elsewhere", () => {
        expect(draftStatus(
            { title: "T", content: "edited", tags: "a", baseUpdatedAt: "v1" }, note,
        )).toBe("diverged");
    });

    it("keeps a draft from an older build that recorded no base version", () => {
        expect(draftStatus(
            { title: "T", content: "edited", tags: "a", baseUpdatedAt: "" }, note,
        )).toBe("restore");
    });

    /**
     * The old test was `draft.updatedAt > note.updatedAt`, comparing a stamp the
     * browser wrote against one the server wrote. A device a few minutes slow
     * lost the comparison and its drafts were deleted without being offered.
     */
    it("does not depend on the device's clock", () => {
        const slowDevice = {
            title: "T",
            content: "typed on a laptop an hour behind",
            tags: "a",
            baseUpdatedAt: "v2",
        };
        expect(draftStatus(slowDevice, note)).toBe("restore");
    });

    it("notices a change in the tags alone", () => {
        expect(draftStatus(
            { title: "T", content: "C", tags: "a,b", baseUpdatedAt: "v2" }, note,
        )).toBe("restore");
    });
});
