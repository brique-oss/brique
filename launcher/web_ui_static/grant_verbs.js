// A right names one action (engine/SECURITY.md): giving a principal several actions on the same targets, a whole
// Context with /ctx/** for instance, records one right per action, each revocable on its own.
export const VERBS = ["call", "read", "write", "create", "define", "control"];

// Use: run the Context's capacities and work with its data. All adds changing its definitions and controlling it.
export const GRANT_PRESETS = { Use: ["call", "read", "write", "create"], All: VERBS };

// The checked actions in their usual order, unknown names dropped.
export function chosenVerbs(checked) {
  return VERBS.filter((verb) => checked.includes(verb));
}

// addRights records one right per action, one after the other, and stops at the first refusal: what was added stays
// in the policy source, to review or remove like any right.
export async function addRights(verbs, addOne) {
  const added = [];
  for (const verb of verbs) {
    if (!(await addOne(verb, verbs.length - added.length === 1))) return { added, failed: verb };
    added.push(verb);
  }
  return { added, failed: "" };
}
