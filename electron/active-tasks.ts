/** The tasks' `once` block (turnContext.ts) with none open. */
export const NO_TASKS_BLOCK = '<active_tasks>\nACTIVE TASKS — No ongoing tasks.\n</active_tasks>';

/**
 * The open tasks as a `once` block, so a list that has not changed is in the
 * history one time and not in every turn (X: @ycyc0421). A task's own text
 * cannot end the block.
 */
export function activeTasksBlock(prompt: string): string {
    const tasks = prompt.trimStart();
    if (!tasks) return NO_TASKS_BLOCK;
    return `<active_tasks>\n${tasks.replaceAll('</active_tasks>', '&lt;/active_tasks&gt;')}\n</active_tasks>`;
}
