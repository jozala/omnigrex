/** Outcome names carry no semantics. Unknown historical or future kinds remain neutral. */
export function outcomeTone(kind?: string): 'neutral' | 'success' | 'attention' {
  switch (kind) {
    case 'change_proposal_published':
    case 'plan_published':
    case 'review_approved':
      return 'success';
    case 'blocked':
    case 'review_changes_requested':
      return 'attention';
    default:
      return 'neutral';
  }
}
