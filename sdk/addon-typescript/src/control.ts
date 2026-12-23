import { LANES } from "./gen/contract.ts";
import type { Delivery } from "./inbox.ts";
import { ANSWER_TIME_MS, type Runner } from "./runner.ts";
import { now, Scope } from "./time.ts";

/**
 * Takes the items of the control lane one by one until intake ends or the panel asks the addon to
 * stop, and tells whether it did.
 */
export async function serveControl(runner: Runner, intake: Scope): Promise<boolean> {
  const pacer = runner.pacer("control");
  while (!intake.aborted) {
    for (const item of await pacer.poll(intake, 1)) {
      switch (item.kind) {
        case "stop":
          // The answer goes first: the panel stops the container once it has it.
          await runner.inbox.answer(item, { result: {} });
          return true;
        case "lifecycle.migrate":
          await takeMigration(runner, item);
          break;
        case "grant.changed":
          await takeGrant(runner, item);
          break;
        default:
          await runner.takeSync(item).answered;
      }
    }
  }
  return false;
}

/** Has the new grant in force before the author's handler looks at it. */
async function takeGrant(runner: Runner, item: Delivery): Promise<void> {
  const scope = new Scope([runner.handling], item.deadline - now() - ANSWER_TIME_MS);
  try {
    await runner.session.refresh(scope, Number(item.body["rev"]) || 0);
  } catch (error) {
    await runner.inbox.answer(item, { error });
    return;
  } finally {
    scope.release();
  }
  await runner.takeSync(item).answered;
}

/** Gives the author's migration as long as the lane lets a lease live. Without its lease the migration comes again. */
async function takeMigration(runner: Runner, item: Delivery): Promise<void> {
  const longest = LANES.control.extendMaxMs;
  const scope = new Scope([runner.handling], longest - ANSWER_TIME_MS);
  const lease = runner.keep(item, longest, () => scope.abort());
  const outcome = await runner.handle(scope, item);
  scope.release();
  await runner.inbox.answer({ ...item, deadline: await lease.release() }, outcome);
}
