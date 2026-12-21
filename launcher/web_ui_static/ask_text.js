// askText asks for one line of text in the page. window.prompt() is not available in the desktop Launcher (Electron
// answers it with nothing), so a removal confirmed by typing a name, or a commit message, would stop silently there.
// It resolves to the text typed, or null when the person cancels.
export function askText(question, { confirmLabel = "OK", placeholder = "" } = {}, doc = globalThis.document) {
  return new Promise((resolve) => {
    const dialog = doc.createElement("dialog");
    dialog.className = "ask-text";
    const form = doc.createElement("form");
    const label = doc.createElement("label");
    label.textContent = question;
    const input = doc.createElement("input");
    input.autocomplete = "off";
    input.placeholder = placeholder;
    label.append(input);
    const row = doc.createElement("div");
    row.className = "action-row";
    const ok = doc.createElement("button");
    ok.className = "btn primary";
    ok.value = "ok";
    ok.textContent = confirmLabel;
    const cancel = doc.createElement("button");
    cancel.className = "btn";
    cancel.value = "cancel";
    cancel.type = "button";
    cancel.textContent = "Cancel";
    cancel.addEventListener("click", () => dialog.close("cancel"));
    row.append(ok, cancel);
    form.append(label, row);
    dialog.append(form);
    // The page handles every form submission itself and prevents the browser's own (app.js): this one closes the dialog
    // here, before that handler, or Enter and the confirm button would leave it open.
    form.addEventListener("submit", (event) => {
      event.preventDefault();
      event.stopPropagation();
      dialog.close("ok");
    });
    dialog.addEventListener("close", () => {
      const answer = dialog.returnValue === "ok" ? input.value : null;
      dialog.remove();
      resolve(answer);
    });
    doc.body.append(dialog);
    dialog.showModal();
    input.focus();
  });
}
