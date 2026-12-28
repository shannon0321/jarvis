// What main.tsx draws: the app, again from the top at a new name of the assistant (lib/assistant-identity.ts). One module
// imports both, so the identity stays in the app's chunk.
import { createElement } from "react";
import { App } from "./App";
import { WithAssistantName } from "./lib/assistant-identity";

export const AppRoot = () => createElement(WithAssistantName, { app: App });
