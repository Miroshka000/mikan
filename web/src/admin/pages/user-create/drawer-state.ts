// The state of the drawer of a new client: the form, the names of one client or of a batch, the
// refusals by field and what a batch made; and the submit, which makes the client or the batch.
import { useState, type FormEvent } from "react";
import { ApiError, errorText, type Schemas } from "../../../api/client";
import { userActions, useTariffs, useUserMutation } from "../../../api/hooks";
import { useToast } from "../../../components/toast";
import { t } from "../../../i18n";
import { MAX_BATCH, MAX_START } from "./batch-names";
import { createErrors, defaultTariffId, draftOf, emptyDraft, specOf, type BatchUser, type Draft, type Errors, type Mode, type Template } from "./model";

export type CreateUser = ReturnType<typeof useCreateUser>;

/**
 * The drawer's state, kept by the drawer rather than by its form: a batch's result takes the
 * form's place, and "Create more" brings the form back as it was.
 */
export function useCreateUser(onCreated: (id: number) => void) {
  const tariffs = useTariffs();
  const [mode, setMode] = useState<Mode>("one");
  const [picked, setPicked] = useState<Template | null>(null);
  const [draft, setDraft] = useState<Draft>(() => emptyDraft());
  const [name, setName] = useState("");
  const [contact, setContact] = useState("");
  const [count, setCount] = useState("10");
  const [start, setStart] = useState("1");
  const [errors, setErrors] = useState<Errors>({});
  const [made, setMade] = useState<BatchUser[] | null>(null);
  const { create, batch, makeOne, makeBatch } = useCreateRequests(onCreated, setErrors, setMade);
  // Until a tariff is picked the form holds the usual one (defaultTariffId).
  const form = draft.tariffId !== undefined ? draft : { ...draft, tariffId: defaultTariffId(tariffs.data) };
  const tariff = tariffs.data?.find((tr) => tr.id === form.tariffId);

  const pick = (tpl: Template | null) => {
    setPicked(tpl);
    setDraft(tpl ? draftOf(tpl) : emptyDraft(form.tariffId));
    setErrors({});
  };

  // A refusal of the names (taken, no number) says nothing any more once they change.
  const namesChanged = () => setErrors((e) => ({ ...e, name_pattern: undefined, count: undefined, start: undefined }));

  const n = Number(count);
  const from = Number(start);
  const countOk = n >= 1 && n <= MAX_BATCH;
  const startOk = start !== "" && from <= MAX_START;
  const submit = (e: FormEvent) => {
    e.preventDefault();
    const errs = createErrors({ mode, form, tariff, tariffs: tariffs.data, name, countOk, startOk });
    setErrors(errs);
    if (Object.keys(errs).length) return;
    const spec = { ...specOf(form), template_id: picked?.id };
    if (mode === "many") {
      makeBatch({ ...spec, count: n, start: from, name_pattern: form.pattern.trim() });
      return;
    }
    makeOne({ ...spec, name: name.trim(), contact: contact.trim() || undefined });
  };
  return { tariffs, create, batch, mode, setMode, picked, pick, form, setDraft, tariff, name, setName, contact, setContact, count, setCount, start, setStart, n, countOk, errors, setErrors, namesChanged, made, setMade, submit };
}

/**
 * The drawer's requests: one client made, its link copied and the drawer told of it, or a batch
 * made, its clients shown. A refusal goes under the fields it names, any other into a toast.
 */
function useCreateRequests(onCreated: (id: number) => void, setErrors: (errors: Errors) => void, setMade: (users: BatchUser[]) => void) {
  const toast = useToast();
  const create = useUserMutation(userActions.create, "users");
  const batch = useUserMutation(userActions.batch, "users");

  const fail = (err: unknown) => {
    if (err instanceof ApiError && Object.keys(err.fields).length) setErrors(err.fields);
    else toast.error(errorText(err));
  };

  const makeBatch = (body: Schemas["CreateUsersBatchInputBody"]) => batch.mutate(body, { onSuccess: (r) => setMade(r.users), onError: fail });
  const makeOne = (body: Schemas["CreateUserInputBody"]) =>
    create.mutate(body, {
      // mutate does not wait for a promise its callback returns: the copy is chained here,
      // and the drawer hears of the client once the toast says whether the link was copied.
      onSuccess: (u) => {
        void navigator.clipboard
          .writeText(u.sub_url)
          .then(
            () => toast.ok(t("userCreate.createdCopied", { name: u.name })),
            () => toast.ok(t("userCreate.created", { name: u.name })),
          )
          .finally(() => onCreated(u.id));
      },
      onError: fail,
    });
  return { create, batch, makeOne, makeBatch };
}
