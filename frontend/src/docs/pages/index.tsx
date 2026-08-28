/**
 * Slug to component. Every page in `nav.ts` needs an entry here; the layout
 * renders a plain "not written yet" for anything missing rather than throwing,
 * so a half-finished page in a branch cannot take the site down.
 */

import type { ComponentType } from "react";

import { Overview } from "./overview";
import { Quickstart } from "./quickstart";
import { Concepts } from "./concepts";
import { PlansPage } from "./plans";
import { Authoring } from "./authoring";
import { LangGraphPage } from "./langgraph";
import { Models } from "./models";
import { Choosing } from "./choosing";
import { Backtesting } from "./backtesting";
import { Duels } from "./duels";
import { Ladder } from "./ladder";
import { Live } from "./live";
import { Webhooks } from "./webhooks";
import { Signing } from "./signing";
import { Contract } from "./contract";
import { Simulation } from "./simulation";
import { Markets } from "./markets";
import { Sandbox } from "./sandbox";
import { ApiReference } from "./api";

/** What a page can ask the surrounding app to do. */
export interface DocContext {
  onNavigate: (slug: string) => void;
  onBuildAgent: () => void;
  onBacktest: () => void;
}

export interface PageProps {
  ctx: DocContext;
}

export const DOC_PAGES: Record<string, ComponentType<PageProps>> = {
  overview: Overview,
  quickstart: Quickstart,
  concepts: Concepts,
  plans: PlansPage,
  authoring: Authoring,
  langgraph: LangGraphPage,
  models: Models,
  choosing: Choosing,
  backtesting: Backtesting,
  duels: Duels,
  ladder: Ladder,
  live: Live,
  webhooks: Webhooks,
  signing: Signing,
  contract: Contract,
  simulation: Simulation,
  markets: Markets,
  sandbox: Sandbox,
  api: ApiReference,
};
