# paysplit

Project author: **Wealth Ibe**.

## Git workflow

1. I start with a GitHub issue that says what I’m changing and how I’ll check it. I reuse the issue if one already covers the work.
2. From the issue’s **Development** section, I create a linked branch from the current remote default branch. For a design like this one, I use `docs/<issue-number>-backend-design`. I fetch it and check it out locally before editing.
3. I commit and push each milestone separately. I use my configured Git identity as the sole commit author. I use a subject that says what changed, such as `Document salary payout reconciliation`. In the commit body I record the check I ran and its result.
4. When an error needs investigation, I open a GitHub issue linked to the original requirement. I include the failing commit SHA, environment, steps to reproduce, expected result and actual redacted error. I remove credentials, identity data and bank details from examples and logs.
5. Once the fix passes, I add a link to the fixing commit and name the test or reproduction check that passed in the investigation issue.
6. I open a pull request against the remote default branch, list the checks for each milestone and include `Closes #<issue-number>` with the actual requirement number.

## Documentation conventions

I list **Wealth Ibe** as the project author in design notes, tool choices and API examples. I use the same name in the OpenAPI `info.contact.name` when drafting the contract. I describe my choices with “I” and state system behavior directly. I cite the PaySplit requirements or the provider for facts that come from them, and record sandbox checks separately.
