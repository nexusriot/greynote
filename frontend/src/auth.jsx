import React, { createContext, useContext, useEffect, useState } from "react";
import { apiFetch } from "./api";
import { clearAllDrafts } from "./drafts";

const AuthCtx = createContext(null);

export function AuthProvider({ children }) {
    const [me, setMe] = useState(null);
    const [loading, setLoading] = useState(true);

    async function refreshMe() {
        try {
            const m = await apiFetch("/api/me");
            setMe(m);
            return m;
        } catch {
            setMe(null);
            return null;
        }
    }

    async function login(email, password) {
        await apiFetch("/api/login", {
            method: "POST",
            body: { email, password },
        });
        await refreshMe();
    }

    async function logout() {
        // Before the request, not after: if the call fails the session is being
        // abandoned anyway, and leaving unsaved drafts behind on a browser
        // someone else may use next is the thing worth avoiding.
        clearAllDrafts();
        try {
            await apiFetch("/api/logout", { method: "POST" });
        } finally {
            setMe(null);
        }
    }

    useEffect(() => {
        (async () => {
            await refreshMe();
            setLoading(false);
        })();
    }, []);

    return (
        <AuthCtx.Provider value={{ me, loading, login, logout, refreshMe }}>
            {children}
        </AuthCtx.Provider>
    );
}

export function useAuth() {
    const v = useContext(AuthCtx);
    if (!v) throw new Error("useAuth must be used inside AuthProvider");
    return v;
}
