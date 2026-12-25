import createClient from 'openapi-fetch';
import type { components, paths } from './schema';

export type Person = components['schemas']['Person'];
export type WorkItem = components['schemas']['WorkItem'];
export type WorkItemState = components['schemas']['WorkItemState'];
export type CIOutcome = components['schemas']['CIOutcome'];

export const api = createClient<paths>();
