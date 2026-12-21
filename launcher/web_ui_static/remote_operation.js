// The instance the page shows in Models and BriqueSec is a local one, or a remote one through its deployment
// (engine/README.md, "Administering a deployed instance"). On a remote one only these screens act: the operation
// names which handler takes a button, or none for an operation that belongs to a local instance.
export function remoteOperationKind(operation) {
  if (operation.startsWith("sec-")) return "security";
  if (operation.startsWith("model-")) return "models";
  return "";
}
