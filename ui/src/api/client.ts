import createClient from 'openapi-fetch';
import type { components, paths } from './schema';

export type Person = components['schemas']['Person'];
export type WorkItem = components['schemas']['WorkItem'];
export type WorkItemState = components['schemas']['WorkItemState'];
export type CIOutcome = components['schemas']['CIOutcome'];
export type WorkItemPage = components['schemas']['WorkItemPage'];
export type PlanRevision = components['schemas']['PlanRevision'];
export type TimelineEntry = components['schemas']['TimelineEntry'];
export type TimelineEntryKind = components['schemas']['TimelineEntryKind'];
export type Author = components['schemas']['Author'];
export type Question = components['schemas']['Question'];
export type Answer = components['schemas']['Answer'];
export type Review = components['schemas']['Review'];
export type InlineComment = components['schemas']['InlineComment'];
export type DiffSide = components['schemas']['DiffSide'];
export type ActionResult = components['schemas']['ActionResult'];
export type NewWorkItem = components['schemas']['NewWorkItem'];
export type CreationResult = components['schemas']['CreationResult'];
export type WorkflowStartList = components['schemas']['WorkflowStartList'];
export type WorkItemTexts = components['schemas']['WorkItemTexts'];
export type TextEdit = components['schemas']['TextEdit'];
export type Mirror = components['schemas']['Mirror'];
export type MirrorFailure = components['schemas']['MirrorFailure'];

export const api = createClient<paths>();
