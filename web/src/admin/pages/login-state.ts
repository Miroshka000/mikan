// The sign-in page's state: the form with its step (the password, then the code if the admin
// has one), its error and the wait after too many tries; and the ways to sign in: the password,
// a passkey, GitHub or Telegram.
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useNavigate, useSearch } from "@tanstack/react-router";
import { useEffect, useRef, useState, type FormEvent } from "react";
import { api, ApiError, errorText, knownCodeText, setCsrf, unwrap, type Schemas } from "../../api/client";
import { qk } from "../../api/hooks";
import { t } from "../../i18n";
import { forgetPasskey, getPasskey, passkeyCancelled, passkeyRpId } from "../../lib/passkey";
import { localPath } from "../../lib/url";

/** A sign-in through GitHub or Telegram waiting for its answer: the ticket GitHub left or Telegram's signed result. */
type External = { via: "github"; ticket: string } | { via: "telegram"; result: string };

/** What GitHub or Telegram sent the browser back with, in the address's fragment; read once and taken out of the address. */
function takeExternal(): External | { error: string } | null {
  const back = new URLSearchParams(window.location.hash.slice(1));
  const ticket = back.get("github"),
    result = back.get("tgAuthResult"),
    error = back.get("github_error");
  if (!ticket && !result && !error) return null;
  window.history.replaceState(null, "", window.location.pathname + window.location.search);
  if (ticket) return { via: "github", ticket };
  if (result) return { via: "telegram", result };
  return { error: error ?? "" };
}

/** The form's fields and messages, the seconds left to wait, and the answer of GitHub or Telegram the address brought back. */
function useLoginForm() {
  const [step, setStep] = useState<"password" | "totp">("password");
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [code, setCode] = useState("");
  const [error, setError] = useState("");
  const [wait, setWait] = useState(0);
  const codeRef = useRef<HTMLInputElement>(null);
  // Set while the code finishes a sign-in through GitHub or Telegram rather than the password.
  const [external, setExternal] = useState<External | null>(null);

  useEffect(() => {
    if (wait <= 0) return;
    const timer = window.setTimeout(() => setWait((w) => w - 1), 1000);
    return () => window.clearTimeout(timer);
  }, [wait]);

  useEffect(() => {
    if (step === "totp") codeRef.current?.focus();
  }, [step]);

  // Back from GitHub or Telegram: the answer is in the address, once.
  const back = useRef(false);
  useEffect(() => {
    if (back.current) return;
    back.current = true;
    const got = takeExternal();
    if (!got) return;
    if ("error" in got) {
      setError(knownCodeText(got.error) ?? t("login.externalFailed"));
      return;
    }
    setExternal(got);
  }, []);

  return { step, setStep, username, setUsername, password, setPassword, code, setCode, error, setError, wait, setWait, codeRef, external, setExternal };
}

export type LoginForm = ReturnType<typeof useLoginForm>;

type SignedIn = (me: Schemas["MeBody"]) => void;

/** Whether it was too many tries; the form then counts down the seconds the server asks for (a minute if it does not say) instead of an error. */
function waitIfTooMany(e: unknown, form: LoginForm): boolean {
  if (!(e instanceof ApiError && e.status === 429)) return false;
  form.setWait(e.retryAfter || 60);
  form.setError("");
  return true;
}

/** The sign-in by the password, or by the answer of GitHub or Telegram; then by the code, if the admin has one. */
function useLoginMutation(form: LoginForm, signedIn: SignedIn) {
  const { step, setStep, username, password, code, setCode, setError, external, setExternal } = form;
  return useMutation({
    mutationFn: () => {
      const totp = step === "totp" ? code : undefined;
      if (external?.via === "github") return unwrap(api.POST("/api/v1/auth/login/github", { body: { ticket: external.ticket, totp } }));
      if (external?.via === "telegram") return unwrap(api.POST("/api/v1/auth/login/telegram", { body: { result: external.result, totp } }));
      return unwrap(api.POST("/api/v1/auth/login", { body: { username, password, totp } }));
    },
    onSuccess: signedIn,
    onError: (e) => {
      if (e instanceof ApiError && e.status === 401) {
        if (e.detail === "totp_required") {
          setStep("totp");
          setError("");
          return;
        }
        if (e.detail === "invalid_totp") {
          setError(t("login.badCode"));
          setCode("");
          return;
        }
        // A sign-in through GitHub or Telegram that did not go through: its own words, back to the start.
        if (external) {
          setError(knownCodeText(e.detail) ?? t("login.externalFailed"));
          setExternal(null);
          setStep("password");
          setCode("");
          return;
        }
        setError(t("login.badCredentials"));
        return;
      }
      if (waitIfTooMany(e, form)) return;
      setError(errorText(e));
    },
  });
}

/** A passkey stands for the password and the code: the device checks who holds it. */
function usePasskeyMutation(form: LoginForm, signedIn: SignedIn) {
  const { setError } = form;
  return useMutation({
    mutationFn: async () => {
      const begin = await unwrap(api.POST("/api/v1/auth/login/passkey/begin"));
      const credential = await getPasskey(begin.options);
      try {
        return await unwrap(api.POST("/api/v1/auth/login/passkey", { body: { ceremony: begin.ceremony, credential } }));
      } catch (e) {
        // A key the panel no longer has (deleted in the settings): the browser is told to forget it, or it would keep offering it.
        if (e instanceof ApiError && e.detail === "passkey_unknown") await forgetPasskey(passkeyRpId(begin.options), credential.id);
        throw e;
      }
    },
    onSuccess: signedIn,
    onError: (e) => {
      if (passkeyCancelled(e)) {
        setError("");
        return;
      }
      if (waitIfTooMany(e, form)) return;
      // The browser refuses a passkey of the panel's domain at another address (its IP).
      if (e instanceof DOMException && e.name === "SecurityError") {
        setError(t("login.passkeyAddress"));
        return;
      }
      if (e instanceof ApiError && e.detail === "passkey_unknown") {
        setError(t("login.passkeyUnknown"));
        return;
      }
      setError(e instanceof ApiError && e.status !== 401 ? errorText(e) : t("login.passkeyFailed"));
    },
  });
}

/** Off to GitHub or Telegram: the panel gives the address to sign in at, which sends the browser back here. */
function useBeginMutation(form: LoginForm) {
  return useMutation({
    mutationFn: async (via: "github" | "telegram") => {
      const r = via === "github" ? await unwrap(api.POST("/api/v1/auth/login/github/begin")) : await unwrap(api.POST("/api/v1/auth/login/telegram/begin"));
      window.location.assign(r.url);
    },
    onError: (e) => {
      if (waitIfTooMany(e, form)) return;
      form.setError(errorText(e));
    },
  });
}

/** The sign-in page's state and its ways to sign in, each ending in the session and the page the admin was going to. */
export function useSignIn() {
  const { next } = useSearch({ from: "/login" });
  const navigate = useNavigate();
  const qc = useQueryClient();
  const form = useLoginForm();
  const { step, wait, external } = form;
  const methods = useQuery({ queryKey: ["login-methods"], queryFn: ({ signal }) => unwrap(api.GET("/api/v1/auth/login/methods", { signal })), retry: false });

  const signedIn = (me: Schemas["MeBody"]) => {
    setCsrf(me.csrf_token, me.admin.id);
    qc.setQueryData(qk.me, me);
    // Only a path of this panel: a link made to send the admin elsewhere after signing in goes to the overview.
    const target = localPath(next);
    void navigate({ to: target });
  };

  // login comes before the effect that runs it: useMutation takes its options (with the answer
  // the effect sends) in an effect of its own, and effects run in the order they are declared.
  const login = useLoginMutation(form, signedIn);
  const passkey = usePasskeyMutation(form, signedIn);
  // The answer GitHub or Telegram sent back signs in at once.
  useEffect(() => {
    if (external && step === "password" && !login.isPending && !login.isSuccess) login.mutate();
    // Once per answer: login is the same mutation throughout.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [external]);
  const begin = useBeginMutation(form);

  const submit = (ev: FormEvent) => {
    ev.preventDefault();
    if (wait > 0 || login.isPending) return;
    login.mutate();
  };

  return { form, methods, login, passkey, begin, submit };
}

export type SignIn = ReturnType<typeof useSignIn>;
