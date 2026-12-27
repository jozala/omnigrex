/** What a person does when something that waited for another Stage did not start. After the merge nothing resumes. */
export const doAgain = (merged = false) =>
  `The timeline tells when something that waited did not start. Then do it again if the page offers it${merged ? '' : ', or resume the work'}.`;
