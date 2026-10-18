import { describe, expect, it } from "vitest";
import { normaliseServerUrl, serverMoved, shareToken } from "../main/ipc.js";

/**
 * People paste whatever they were given — a whole link, or the token out of
 * it. Both have to reach the API as the bare token.
 */
describe("shareToken", () => {
    it("takes the token out of a share link", () => {
        expect(shareToken("http://notes.example.com/share/abc123")).toBe("abc123");
        expect(shareToken("http://notes.example.com/share/abc123?x=1#top")).toBe("abc123");
        expect(shareToken("http://notes.example.com/api/share/abc123")).toBe("abc123");
    });

    it("passes a bare token through, trimmed", () => {
        expect(shareToken("  abc123  ")).toBe("abc123");
    });

    it("survives nothing at all", () => {
        expect(shareToken(undefined)).toBe("");
        expect(shareToken("")).toBe("");
    });
});

/**
 * Pointing the app at a different server drops the session cookie and the
 * cached notes — they belong to the server that issued them. Which makes
 * "is this a different server?" a question worth getting right in both
 * directions: a wrong yes signs the user out for nothing, a wrong no sends the
 * previous server's token to the new host.
 */
describe("serverMoved", () => {
    it("ignores a trailing slash and surrounding space", () => {
        expect(serverMoved("http://host:38080", "http://host:38080/")).toBe(false);
        expect(serverMoved("http://host:38080/", "http://host:38080")).toBe(false);
        expect(serverMoved("http://host:38080", "  http://host:38080  ")).toBe(false);
        expect(serverMoved("http://host:38080", "http://host:38080///")).toBe(false);
    });

    it("notices a real move", () => {
        expect(serverMoved("http://host:38080", "http://elsewhere:38080")).toBe(true);
        expect(serverMoved("http://host:38080", "https://host:38080")).toBe(true);
        expect(serverMoved("http://host:38080", "http://host:9999")).toBe(true);
    });

    it("treats an unset address as a move to whatever is given", () => {
        expect(serverMoved(null, "http://host:38080")).toBe(true);
        expect(serverMoved(undefined, "")).toBe(false);
    });
});

describe("normaliseServerUrl", () => {
    it("is the form stored and compared", () => {
        expect(normaliseServerUrl("  http://host:38080//  ")).toBe("http://host:38080");
        expect(normaliseServerUrl(null)).toBe("");
    });
});
