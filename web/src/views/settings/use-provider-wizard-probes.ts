import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import type { HarnessDescriptor } from "../../lib/harness-descriptors";
import { presetTestable, testableKey, type LauncherPreset, type PresetForm } from "../../lib/launcher-presets";
import { discoverProvider, testGateway, testPreset } from "../../lib/provider-wizard-api";
import { autoCheckable, mergeDiscovered, PROVIDER_INPUT_IDLE_MS, referencePending, testModel, type ProviderForm, type ProviderView, type TestResult } from "../../lib/providers";
import type { SetProviderForm } from "./use-provider-wizard-form";

export type KeyTest = { running: true } | { running: false; result: TestResult };
export type FoundModels = { n: number; error?: string; check: boolean };
type Discovery = { running: true } | { running: false; request: AbortController; found: FoundModels };

export function usePresetKeyTest(preset: LauncherPreset | undefined, form: PresetForm) {
  const [keyTest, setKeyTest] = useState<KeyTest | null>(null);
  const request = useRef<AbortController>(null);
  const eligible = !!preset && presetTestable(preset) && !form.key_by_reference && testableKey(form.api_key);

  async function retest() {
    if (!preset || !eligible) return;
    request.current?.abort();
    const controller = new AbortController();
    request.current = controller;
    setKeyTest({ running: true });
    const result = await testPreset(preset, form, controller.signal);
    if (!controller.signal.aborted) setKeyTest({ running: false, result });
  }

  useLayoutEffect(() => {
    setKeyTest(null);
    if (!eligible) return;
    const timer = setTimeout(() => void retest(), PROVIDER_INPUT_IDLE_MS);
    return () => {
      clearTimeout(timer);
      request.current?.abort();
    };
  }, [preset, form.api_key, form.key_by_reference, form.model]);

  return { keyTest, retest };
}

export function useGatewayProbes({
  open, active, choice, f, old, blocked, setF, descriptor,
}: {
  open: boolean;
  active: boolean;
  choice: string;
  f: ProviderForm;
  old: ProviderView | null;
  blocked: boolean;
  setF: SetProviderForm;
  descriptor?: HarnessDescriptor;
}) {
  const [probeModel, setProbeModel] = useState("");
  const [discovery, setDiscovery] = useState<Discovery | null>(null);
  const [connectionTest, setConnectionTest] = useState<KeyTest | null>(null);
  const [attempted, setAttempted] = useState(false);
  const discoveryRequest = useRef<AbortController>(null);
  const testRequest = useRef<AbortController>(null);
  const testAfter = useRef<AbortController>(null);
  const [urlTyping, setUrlTyping] = useState(false);
  const model = testModel(f);
  const modelToTest = probeModel.trim() || model;
  const stored = old?.name ?? null;
  const { endpoint_id, kind, agent, api, base_url, auth, api_key, key_by_reference, headers, headers_touched, via_machine, effort } = f;
  const connection = useMemo(
    () => ({ endpoint_id, kind, agent, api, base_url, auth, api_key, key_by_reference, headers, headers_touched, via_machine }),
    [endpoint_id, kind, agent, api, base_url, auth, api_key, key_by_reference, headers, headers_touched, via_machine],
  );
  const probe = { ...connection, auth_found: f.auth_found, effort };
  const canProbe = open && !blocked && !endpoint_id.trim() && descriptor?.supports_model_probe !== false && !referencePending(f);
  const autoReady = canProbe && active && !attempted && autoCheckable(f, old, descriptor);
  const autoCheck = autoReady && !urlTyping;
  const found = discovery && !discovery.running ? discovery.found : null;

  // Editing a connection retires both requests. Model and effort edits retire only its test.
  useLayoutEffect(() => {
    setDiscovery(null);
    setAttempted(false);
    setF((current) => current.auth_found ? { ...current, auth_found: "" } : current);
    return () => {
      discoveryRequest.current?.abort();
      testAfter.current = null;
    };
  }, [open, choice, connection, setF]);

  useLayoutEffect(() => {
    setConnectionTest(null);
    return () => testRequest.current?.abort();
  }, [open, choice, connection, modelToTest, effort, setF]);

  useLayoutEffect(() => {
    if (!active) setUrlTyping(false);
  }, [active]);

  async function runTest() {
    if (!canProbe) return;
    setAttempted(true);
    testRequest.current?.abort();
    const controller = new AbortController();
    testRequest.current = controller;
    setConnectionTest({ running: true });
    const result = await testGateway(probe, stored, modelToTest, controller.signal, descriptor);
    if (controller.signal.aborted) return;
    setConnectionTest({ running: false, result });
    // A model list may answer without validating the key, so only a passing test determines Automatic.
    const method = result.ok ? result.auth : undefined;
    if (method) setF((current) => current.auth === "auto" && !controller.signal.aborted ? { ...current, auth_found: method } : current);
  }

  async function runDiscover(check = false) {
    if (!canProbe) return;
    setAttempted(true);
    discoveryRequest.current?.abort();
    const controller = new AbortController();
    discoveryRequest.current = controller;
    testAfter.current = check ? controller : null;
    setDiscovery({ running: true });
    const result = await discoverProvider(probe, stored, controller.signal, descriptor);
    if (controller.signal.aborted) return;
    const list = result.models;
    if (list) setF((current) => {
      if (controller.signal.aborted) return current;
      const models = mergeDiscovered(current.models, list, current.kind === "api" && current.api === "chat");
      return { ...current, models, model: current.model || models.find((m) => m.checked)?.id || "" };
    });
    setDiscovery({ running: false, request: controller, found: { n: list?.length ?? 0, error: result.error, check } });
  }

  useLayoutEffect(() => {
    if (!autoCheck) return;
    const timer = setTimeout(() => void runDiscover(true), PROVIDER_INPUT_IDLE_MS);
    return () => clearTimeout(timer);
  }, [autoCheck, choice, connection]);

  // Run after discovery merges the models into the form. Even on a list error, test a model we already know.
  useEffect(() => {
    if (!discovery || discovery.running || discovery.request !== testAfter.current) return;
    testAfter.current = null;
    const standing = !testRequest.current?.signal.aborted && (connectionTest?.running || connectionTest?.result.ok);
    if (modelToTest && !standing) void runTest();
  }, [discovery]);

  return {
    probeModel, setProbeModel, model, found, canProbe,
    testing: connectionTest?.running ?? false,
    test: connectionTest && !connectionTest.running ? connectionTest.result : null,
    discovering: discovery?.running ?? false,
    waiting: autoCheck ? "wait" as const : autoReady ? "leave" as const : !old && !attempted ? "hint" as const : null,
    setUrlTyping,
    testByHand: () => {
      testAfter.current = null;
      void runTest();
    },
    runDiscover,
  };
}
