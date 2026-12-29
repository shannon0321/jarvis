import { readFileSync } from "node:fs";
import { dirname, relative, resolve, sep } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import ts from "typescript";

const project = fileURLToPath(new URL("../", import.meta.url));
const extensions = [".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs"];
const excluded = ["**/*.test.*", "**/*.spec.*", "**/*.bench.*", "**/*.d.ts", "**/*.d.mts", "**/*.d.cts", "**/test-setup.*", "src/test-support/**", "src/showcase/**"];
const nameOf = (root, file) => relative(root, file).split(sep).join("/");

/** Eager module edges. A dynamic import owns a separate loading boundary. */
export function staticImports(source) {
  const imports = [];
  for (const statement of source.statements) {
    if (ts.isImportDeclaration(statement) && ts.isStringLiteral(statement.moduleSpecifier)) {
      const clause = statement.importClause;
      if (clause?.isTypeOnly) continue;
      const named = clause?.namedBindings;
      if (!clause?.name && named && ts.isNamedImports(named) && named.elements.length && named.elements.every((item) => item.isTypeOnly)) continue;
      imports.push(statement.moduleSpecifier.text);
    } else if (ts.isExportDeclaration(statement) && !statement.isTypeOnly && statement.moduleSpecifier && ts.isStringLiteral(statement.moduleSpecifier)) {
      const named = statement.exportClause;
      if (named && ts.isNamedExports(named) && named.elements.length && named.elements.every((item) => item.isTypeOnly)) continue;
      imports.push(statement.moduleSpecifier.text);
    } else if (ts.isImportEqualsDeclaration(statement) && !statement.isTypeOnly && ts.isExternalModuleReference(statement.moduleReference)) {
      const specifier = statement.moduleReference.expression;
      if (specifier && ts.isStringLiteral(specifier)) imports.push(specifier.text);
    }
  }
  return imports;
}

/** Lines of casts that skip the type check: an assertion of an assertion, or one to `any`. Guards and `as const` pass. */
export function uncheckedAssertions(source) {
  const lines = [];
  const cast = (node) => ts.isAsExpression(node) || ts.isTypeAssertionExpression(node);
  function visit(node) {
    if (cast(node)) {
      let value = node.expression;
      while (ts.isParenthesizedExpression(value)) value = value.expression;
      if (cast(value) || node.type.kind === ts.SyntaxKind.AnyKeyword) lines.push(source.getLineAndCharacterOfPosition(node.getStart(source)).line + 1);
    }
    ts.forEachChild(node, visit);
  }
  visit(source);
  return lines;
}

/** One parse of every production module: its eager edges and its unchecked casts (`file:line`). */
function scanSources(root) {
  const configPath = resolve(root, "tsconfig.json");
  const config = ts.readConfigFile(configPath, ts.sys.readFile);
  if (config.error) throw new Error(ts.flattenDiagnosticMessageText(config.error.messageText, "\n"));
  const { options } = ts.parseJsonConfigFileContent(config.config, ts.sys, dirname(configPath));
  const files = ts.sys.readDirectory(root, extensions, excluded, ["src/**/*"]);
  const graph = new Map(files.map((file) => [nameOf(root, file), new Set()]));
  const casts = [];
  const projection = [];
  const cache = ts.createModuleResolutionCache(root, ts.createGetCanonicalFileName(ts.sys.useCaseSensitiveFileNames), options);
  for (const file of files) {
    const from = nameOf(root, file);
    const ast = ts.createSourceFile(file, readFileSync(file, "utf8"), ts.ScriptTarget.Latest);
    if (ast.text.includes("<select")) {
      function checkControl(node) {
        if ((ts.isJsxOpeningElement(node) || ts.isJsxSelfClosingElement(node)) && node.tagName.getText(ast) === "select") {
          projection.push({ layer: "native select", from, to: `use ui/Select at line ${ast.getLineAndCharacterOfPosition(node.getStart(ast)).line + 1}` });
        }
        ts.forEachChild(node, checkControl);
      }
      checkControl(ast);
    }
    if (workRenderers.has(from)) {
      for (const line of rawWorkReaders(ast)) projection.push({ layer: "work renderer", from, to: `raw result at line ${line}` });
    }
    if (composition.test(from)) {
      for (const line of mainComparisons(ast)) projection.push({ layer: "conversation role", from, to: `assistant.main comparison at line ${line}` });
    }
    for (const line of uncheckedAssertions(ast)) casts.push(`${from}:${line}`);
    const edges = graph.get(from);
    for (const specifier of staticImports(ast)) {
      const found = ts.resolveModuleName(specifier, file, options, ts.sys, cache).resolvedModule;
      if (found?.isExternalLibraryImport) continue;
      const target = found && nameOf(root, found.resolvedFileName);
      if (graph.has(target)) edges.add(target);
    }
  }
  return { graph, casts, projection };
}

export const readDependencyGraph = (root = project) => scanSources(root).graph;

/** Tarjan's search returns components once, including a module that statically imports itself. */
export function runtimeCycles(graph) {
  const visited = new Map();
  const stack = [];
  const open = new Set();
  const cycles = [];
  function visit(file) {
    const node = { index: visited.size, low: visited.size };
    visited.set(file, node);
    stack.push(file);
    open.add(file);
    for (const next of graph.get(file)) {
      if (!visited.has(next)) {
        visit(next);
        node.low = Math.min(node.low, visited.get(next).low);
      } else if (open.has(next)) {
        node.low = Math.min(node.low, visited.get(next).index);
      }
    }
    if (node.low !== node.index) return;
    const component = [];
    let member;
    do {
      member = stack.pop();
      open.delete(member);
      component.push(member);
    } while (member !== file);
    if (component.length > 1 || graph.get(file).has(file)) cycles.push(component.sort());
  }
  for (const file of graph.keys()) if (!visited.has(file)) visit(file);
  return cycles.sort((a, b) => a[0].localeCompare(b[0]));
}

const workRenderers = new Set([
  "src/views/chat/WorkOperationRow.tsx", "src/views/chat/A2ACard.tsx",
  "src/views/chat/WorkToolCard.tsx", "src/views/chat/ScheduleActionCard.tsx",
  "src/views/assistant/WorkFeedCard.tsx", "src/views/assistant/Handoff.tsx",
]);
const workDecoders = /\/(?:a2a-cards|legacy-work-receipt|persona-tool-call|schedule-cards|work-actions|work-collaboration|work-process|work-receipt)\.ts$/;

export function rawWorkReaders(source) {
  const lines = [];
  function visit(node) {
    if (ts.isPropertyAccessExpression(node) &&
      (node.name.text === "tool_input" || node.name.text === "work_receipt" ||
        node.name.text === "text" && ts.isPropertyAccessExpression(node.expression) && node.expression.name.text === "result" ||
        ts.isIdentifier(node.expression) && node.expression.text === "JSON" && node.name.text === "parse")) {
      lines.push(source.getLineAndCharacterOfPosition(node.getStart(source)).line + 1);
    }
    ts.forEachChild(node, visit);
  }
  visit(source);
  return lines;
}

/** Lines that compare an id with the hub's `assistant.main`. What a conversation is has one answer
 *  (src/lib/conversation-role.ts); a view that works it out again disagrees with it on the next route or load order. */
export function mainComparisons(source) {
  const lines = [];
  const names = (node) => ts.isIdentifier(node) ? node.text : ts.isPropertyAccessExpression(node) ? node.name.text : "";
  const main = (node) => ts.isPropertyAccessExpression(node) && node.name.text === "main" && names(node.expression) === "assistant";
  const equality = new Set([ts.SyntaxKind.EqualsEqualsEqualsToken, ts.SyntaxKind.ExclamationEqualsEqualsToken]);
  function visit(node) {
    if (ts.isBinaryExpression(node) && equality.has(node.operatorToken.kind) && (main(node.left) || main(node.right))) {
      lines.push(source.getLineAndCharacterOfPosition(node.getStart(source)).line + 1);
    }
    ts.forEachChild(node, visit);
  }
  visit(source);
  return lines;
}

const transport = new Set(["src/lib/api.ts", "src/lib/store.ts", "src/lib/extension-api.ts", "src/lib/sidebar-api.ts"]);
const isTransport = (file) => transport.has(file) || file.startsWith("src/lib/store-");
const models = new Set(["src/lib/timeline-types.ts", "src/lib/turn-upcast.ts", "src/lib/turn-usage.ts", "src/lib/task-association.ts",
  "src/lib/turn-supervision.ts", "src/lib/turn-content.ts", "src/lib/turn-position.ts", "src/lib/turn-input.ts",
  "src/lib/stable-lines.ts", "src/lib/work-groups.ts", "src/lib/model-change.ts", "src/lib/work-process.ts",
  "src/lib/work-operation.ts", "src/lib/work-collaboration.ts", "src/lib/work-step.ts", "src/lib/work-actions.ts", "src/lib/decision-drafts.ts", "src/lib/session-entity.ts",
  "src/lib/chat-lines.ts", "src/lib/feed-content.ts", "src/lib/feed-lines.ts",
  "src/lib/work-receipt.ts", "src/lib/legacy-work-receipt.ts", "src/lib/tool-association.ts", "src/lib/tool-outcome.ts",
  "src/lib/transcript-items.ts", "src/lib/turn-labels.ts", "src/lib/turn-segments.ts"]);
const primitives = new Set(["src/ui/atoms.tsx", "src/ui/icons.tsx", "src/ui/StatusMark.tsx", "src/ui/menu-model.ts", "src/ui/overlay.ts"]);
const composition = /^(?:src\/(?:admin|features|screen|views)\/|src\/(?:App\.tsx|main\.tsx|sw\.ts)$)/;
const presentation = (file) => file.startsWith("src/ui/") || composition.test(file);

// A split or a barrel between the chat and a deferred panel must preserve the loading boundary.
export function eagerDependencies(graph, roots) {
  const seen = new Set(roots);
  for (const file of seen) {
    for (const next of graph.get(file) ?? []) seen.add(next);
  }
  return seen;
}

export function layerViolations(graph) {
  const violations = [];
  const app = eagerDependencies(graph, ["src/App.tsx"]);
  const setup = eagerDependencies(graph, ["src/App.tsx", "src/views/Settings.tsx", "src/views/settings/Connections.tsx",
    "src/views/settings/A2APeerCard.tsx", "src/views/inbox/InboxPage.tsx",
    "src/views/todos/ExternalDelegations.tsx", "src/ui/A2ABadges.tsx", "src/views/todos/A2AArtifactList.tsx"]);
  const tasks = eagerDependencies(graph, ["src/views/assistant/Tasks.tsx", "src/lib/assistant-entries.ts", "src/lib/todo-place.ts"]);
  const deferredPages = new Set(["src/views/agents/AgentArchives.tsx", "src/views/RequestPage.tsx",
    "src/views/inbox/InboxPage.tsx"]);
  const chat = eagerDependencies(graph, ["src/views/chat/ChatView.tsx", "src/views/chat/TurnChanges.tsx"]);
  for (const [from, edges] of graph) {
    for (const to of edges) {
      let layer;
      if (workRenderers.has(from) && workDecoders.test(to)) layer = "work projection";
      else if (isTransport(from) && presentation(to)) layer = "transport";
      else if (models.has(from) && (isTransport(to) || presentation(to))) layer = "domain model";
      else if (from.startsWith("src/lib/") && presentation(to)) layer = "library";
      else if (app.has(from) && deferredPages.has(to)) layer = "secondary route";
      else if (setup.has(from) && /\/(?:A2AAdd(?:Standard|Lease)Dialog|A2ATasks|Connections|ExternalDelegations)\.tsx$/.test(to)) layer = "connection setup";
      else if (tasks.has(from) && /\/(?:ParkedTaskRow|FinishedTaskRows|todo-seen|task-wait)\.tsx?$/.test(to)) layer = "optional task detail";
      else if (chat.has(from) && (to === "src/views/session/TerminalPanel.tsx" || to === "src/lib/session-review.ts")) layer = "deferred chat feature";
      else if ((primitives.has(from) || from.startsWith("src/ui/stream/")) && (isTransport(to) || composition.test(to))) layer = "UI primitive";
      else if (from.startsWith("src/ui/") && (isTransport(to) || composition.test(to))) layer = "shared UI";
      if (layer) violations.push({ layer, from, to });
    }
  }
  return violations;
}

const views = (dir, ...names) => names.map((name) => `src/views/${dir}/${name}.tsx`);
const extensionDecoders = ["src/lib/extension-ui-decode.ts", "src/lib/extension-ui-v6-decode.ts"];
const htmlCard = ["src/views/extensions/HtmlCard.tsx", "src/lib/html-runtime/host.ts", "src/lib/html-bridge.ts", "src/lib/html-actions.ts"];

/** Loading boundaries of named modules. `deferred` modules stay out of the roots' eager graph and load on demand;
 *  `eager` ones stay in it, since ordinary chat rows, inline media and their decoders draw synchronously; an `alone`
 *  root imports nothing. A rule naming a module the graph lacks is stale and fails too. */
export const boundaries = [
  { name: "interaction card", roots: ["src/main.tsx", "src/App.tsx", "src/views/chat/ChatView.tsx"], deferred: views("chat", "InteractionCard"),
    eager: views("chat", "InteractionCardSlot") },
  { name: "optional interaction card", roots: ["src/views/chat/InteractionCard.tsx"], eager: views("chat", "QuestionCard", "ElicitationCard", "PermissionCard"),
    deferred: views("chat", "CommandScreenCard", "ConnectionApproval", "CardBlockedLine", "ReadOnlyInteractionCard") },
  { name: "assistant faces", roots: ["src/main.tsx", "src/App.tsx"], deferred: ["src/ui/Faces.tsx", "src/ui/assistant-faces.ts", ...views("names", "NamesSettings", "Welcome")] },
  { name: "shared chats", roots: ["src/main.tsx", "src/App.tsx"], deferred: ["src/lib/room-talk.ts", ...views("people", "PeopleList", "ConnectDialog", "SharedChat", "RoomTranscript", "PeoplePage", "NewGroup")] },
  { name: "comment highlights", roots: ["src/main.tsx"], deferred: views("chat", "CommentHighlights") },
  { name: "work row", roots: ["src/main.tsx", "src/views/chat/WorkGroup.tsx", "src/views/chat/ChatView.tsx"],
    eager: views("chat", "ActionRow", "ThinkingRow", "OrphanToolResult", "PlanCard", "StepTelemetry"),
    deferred: [...views("chat", "VisualizationCard", "SubagentCard", "ChildSessionCard"), "src/views/assistant/Handoff.tsx", "src/lib/compact-recovery.ts"] },
  { name: "tooltip library", roots: ["src/main.tsx", "src/App.tsx"], deferred: ["src/ui/UiTooltip.tsx"] },
  { name: "after the first paint", roots: ["src/main.tsx", "src/App.tsx"], deferred: ["src/lib/attention-signals.ts", "src/views/agents/ListNotices.tsx"] },
  { name: "inline image", roots: ["src/views/chat/SegmentView.tsx"], eager: ["src/views/chat/TurnImages.tsx", "src/ui/ReplyImages.tsx", "src/ui/ExternalImage.tsx"] },
  { name: "image viewer", roots: ["src/main.tsx", "src/views/chat/SegmentView.tsx", "src/views/extensions/ViewBody6.tsx"],
    deferred: ["src/ui/ImageViewer.tsx", "src/views/chat/ChatImageViewer.tsx", "src/ui/ImageEditor.tsx"] },
  { name: "image geometry", roots: ["src/lib/image-edit.ts"], deferred: ["src/lib/image-zoom.ts"] },
  { name: "image geometry", roots: ["src/lib/image-fit.ts"], alone: true },
  { name: "extension startup", roots: ["src/main.tsx", "src/App.tsx"],
    eager: ["src/views/extensions/ExtensionNavigation.tsx", "src/lib/extension-ui-places.ts"],
    deferred: ["src/views/extensions/ExtensionSlots.tsx", "src/views/settings/ExtensionView.tsx", ...extensionDecoders] },
  { name: "extension view", roots: ["src/views/extensions/ViewBody.tsx"], deferred: [...extensionDecoders, ...views("extensions", "CodeViews", "DiffReview")] },
  { name: "extension view", roots: ["src/views/settings/ExtensionView.tsx"], eager: extensionDecoders,
    deferred: ["src/views/settings/NativeExtensionUI.tsx", "src/lib/extension-ui-stream.ts", "src/lib/extension-ui-app-stream.ts"] },
  { name: "assistant card", roots: ["src/views/extensions/AssistantCard.tsx"], deferred: [...views("extensions", "ViewBody", "ExtensionChart"), ...htmlCard] },
  { name: "html card", roots: ["src/main.tsx", "src/views/chat/ChatView.tsx"], deferred: htmlCard },
  { name: "dialog", roots: ["src/views/machines/AddComputerEntry.tsx", "src/views/assistant/Readiness.tsx", "src/views/assistant/PersonaPicker.tsx",
    "src/views/chat/ModelPill.tsx", "src/views/chat/SessionDialogs.tsx", "src/views/CloseAgentHost.tsx"],
  deferred: ["src/views/machines/AddComputer.tsx", "src/views/assistant/LookUpload.tsx", ...views("chat", "SessionModelPanel", "SessionWorktreeCleanup", "CloseAgentDialog")] },
  { name: "dialog", roots: ["src/views/Settings.tsx"],
    deferred: views("settings", "ProviderWizard", "ProviderWizardConnect", "ProviderWizardModels", "ProviderWizardPresets", "ProviderImport", "ProviderPaste", "ProviderScope") },
  { name: "panel", roots: ["src/views/Machines.tsx"], deferred: views("machines", "NetworkPanel", "PortsProcessesPanel") },
  { name: "panel", roots: ["src/ui/Mermaid.tsx"], deferred: ["src/ui/MermaidViewer.tsx"] },
  { name: "panel", roots: ["src/main.tsx"], deferred: ["src/views/TokenHeatmap.tsx"] },
  { name: "task", roots: ["src/main.tsx"], deferred: views("cockpit", "TaskBrief", "Recovery", "AgentInspector") },
  { name: "split helper", roots: ["src/main.tsx", "src/App.tsx"],
    deferred: [...["file-reader", "git-files", "usage-groups", "preview", "terminals", "workflow-run", "agent-inspector", "palette-search", "look-upload"].map((name) => `src/lib/${name}.ts`), "src/views/assistant/PersonaPicker.tsx"] },
  { name: "split helper", roots: ["src/views/chat/ActionRow.tsx", "src/lib/tool-detail.ts"], deferred: ["src/lib/compare.ts"] },
  { name: "split helper", roots: ["src/lib/diff-lines.ts"], alone: true },
  { name: "split helper", roots: ["src/lib/session-review.ts"], deferred: ["src/lib/code-view.ts"] },
];

export function boundaryViolations(graph, rules = boundaries) {
  const violations = [];
  for (const { name, roots, deferred = [], eager = [], alone = false } of rules) {
    const missing = [...roots, ...deferred, ...eager].filter((file) => !graph.has(file));
    if (missing.length) {
      for (const to of missing) violations.push({ layer: name, from: "rule", to, kind: "stale" });
      continue;
    }
    const loaded = eagerDependencies(graph, roots);
    for (const from of loaded) {
      for (const to of graph.get(from)) {
        if (deferred.includes(to) || (alone && roots.includes(from))) violations.push({ layer: name, from, to });
      }
    }
    for (const to of eager) if (!loaded.has(to)) violations.push({ layer: name, from: roots.join(" + "), to, kind: "eager" });
  }
  return violations;
}

const describeViolation = ({ layer, from, to, kind }) =>
  kind === "stale" ? `The ${layer} boundary names ${to}, which is not a production module`
    : kind === "eager" ? `The ${layer} boundary needs ${to} in the eager graph of ${from}`
      : `Forbidden ${layer} import ${from} → ${to}`;

export function checkArchitecture(root = project) {
  const { graph, casts, projection } = scanSources(root);
  return { modules: graph.size, cycles: runtimeCycles(graph), violations: [...layerViolations(graph), ...boundaryViolations(graph), ...projection], casts };
}

if (process.argv[1] && import.meta.url === pathToFileURL(resolve(process.argv[1])).href) {
  const { modules, cycles, violations, casts } = checkArchitecture();
  for (const component of cycles) console.error(`Runtime cycle involving ${component.join(", ")}`);
  for (const violation of violations) console.error(describeViolation(violation));
  for (const at of casts) console.error(`Unchecked cast (chained assertion or \`as any\`) at ${at}`);
  console.log(`Web architecture checked ${modules} modules, ${cycles.length} runtime cycles, ${violations.length} forbidden imports, ${casts.length} unchecked casts`);
  if (cycles.length || violations.length || casts.length || !modules) process.exitCode = 1;
}
