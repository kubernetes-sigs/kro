# Contributing Guidelines

Thank you for your interest in contributing to the project. Whether it's a bug report, new feature, correction, or additional documentation, we greatly value feedback and contributions from our community.

Please read through this document before submitting any issues or pull requests to ensure we have all the necessary information to effectively respond to your bug report or contribution.

## Reporting Bugs/Feature Requests

We welcome you to use the GitHub issue tracker to report bugs or suggest features.

Before filing an issue, please check to see if there's an existing or recently closed issue. If a similar issue already exists, please consider adding an upvote and your own details.

Please try to include detailed descriptions in issues. Details like these are incredibly useful:

* A reproducible test case or series of actions you took to discover the issue;
* The version being used, or commit if a local build;
* Any modifications you've made that may be relevant to the issue;
* Any details about your environment or deployment that may be interesting

Note to keep things tidy and moving along, the maintainers may close issues that appear to be duplicates, are incomplete, or have no discussion for a period of time.

If an issue is closed, and you feel like it needs to be open, we are always open to discussion.


## Contributing via Pull Requests
Contributions via pull requests are much appreciated. Before sending us a pull request, please:

1. Check existing open or recently merged pull requests to ensure someone else hasn't addressed the problem already.
2. Allow for time to discuss any significant work. Conversation can be driven on issues, or Work-in-progress (WIP) PRs can work as well (use "WIP" in your PR title). This is an active project with specific goals, it's best to discuss major changes.
3. Work against the latest source on the *main* branch.

Unless the work is very obvious (e.g. a few lines to fix a bug), please make sure your PR has a related Issue. If there are no existing issues, please create one to describe the need.

If you are planning a new feature or otherwise significant changes or refactors, consider creating a [design proposal](./docs/design/proposals/FORMAT.md). We can help make a call with you, and may suggest you create one depending on the scope of your PR.

To send create a Pull Request, please:

1. Fork the repository.
2. Make commits in your fork.
   * Please focus on the specific change you are contributing. While many PRs require multiple commits, if commits start addressing other issues, please migrate these changes to another PR. 
   * Please use single-intent commits, squashing intermediate updates and fixes. This helps PR review and makes rebases and merges smoother.
   * If changes include large scale reformats, please separate these changes into their own commits. This makes it easier to review reformats and implementation changes together in the same PR.
   * Please use clear commit messages, describing your committed changes.
3. Please ensure local tests pass.
   * We can't start meaningful review and discussion if tests are failing.
   * Feel free to update any tests that require it; often failing tests are simply related to changes in the PR.
   * If you are adding new functionality, please include tests along with your changes.
4. Create a PR from your fork, answering any default questions in the pull request interface.
   * If you used AI tools, say so in the description. See [AI-assisted contributions](#ai-assisted-contributions).
5. Monitor for automated CI failures reported in the pull request, and stay involved in the conversation (followups, rebases, etc are all part of the process).

GitHub provides nice documentation on [forking a repository](https://help.github.com/articles/fork-a-repo/) and [creating a pull request](https://help.github.com/articles/creating-a-pull-request/).

As with issues above, to keep things tidy and moving along, the maintainers may close PRs that appear to be duplicates, are incomplete and have no discussion for a period of time, or that don't follow the process in spirit.

If a PR is closed, and you feel like it needs to be open, we are always open to discussion.


## AI-assisted contributions

kro follows the Kubernetes project's
[AI Guidance](https://git.k8s.io/community/contributors/guide/contributing.md#ai-guidance).
In short:

* You may use AI tools to help write code, docs, issues and proposals. You are the author, and you
  are responsible for every line.
* Disclose AI assistance once, in the PR or issue description or in a comment on it. For example:
  "This PR was written in part with the assistance of generative AI." You do not need to repeat it
  on every comment or commit.
* Do not credit AI tools in commits. That means no `Co-authored-by`, `Assisted-by`, `Generated-by`
  or similar trailers naming a tool or agent, and no AI-generated commit messages. Disclosure
  belongs in the PR, where reviewers see it. Commit history records the people accountable for the
  change.
* Understand your change and verify that it changes the implementation the way you intend before
  you open the PR: read it, build it, run the tests, and test the behavior you claim. Do not leave
  the first review of generated code to the maintainers.
* Answer review comments yourself. Reviewers want to talk with you, not with your tool's output.

What this means in kro:

* **Keep it small and explained.** Large generated PRs, generated refactors, and changes without a
  related issue or discussion will likely be closed (see [Contributing via Pull Requests](#contributing-via-pull-requests)).
* **Show your evidence.** If the PR claims something about behavior, compatibility or upgrades,
  say how you checked it: the commands you ran, a test that fails before the change and passes
  after, or real output. A claim derived from reading the code is not testing.
* **Understand it well enough to defend it.** If you cannot explain why a change is correct, or
  the change or your replies to review are blind-authored by an agent or cut-and-pasted model
  output, the PR or issue will likely be closed.

Maintainers may close any issue, PR or proposal that does not meet this bar without a detailed
review. Our reviewers are volunteers, and their time is the project's scarcest resource. If your
contribution was closed and you are ready to engage directly, you are welcome to reopen the
conversation following the guidance above.

**Maintainers and reviewers.** kro maintainers and reviewers use AI tools in their work on the
project, including code, docs, triage and review. This section is their standing disclosure, so
their PRs and review comments do not repeat it. Everything else here applies to them in full: they
are accountable for what they submit and approve, and they do not credit tools in commits.


## Development setup

Setup the [local environment](docs/developer-getting-started.md) to build and test the code locally.

## Finding contributions to work on
Looking at the existing issues is a great way to find something to work on. As the project uses the default GitHub issue labels (enhancement/bug/duplicate/help wanted/invalid/question/wontfix), looking at any 'help wanted' issues is a great place to start.


## Code of Conduct

This project has adopted the [Kubernetes Community Code of Conduct](https://git.k8s.io/community/code-of-conduct.md)


## Security

If you discover a potential security issue in this project, report it privately through the
Kubernetes security process described in [SECURITY.md](SECURITY.md). Reports go to the
Kubernetes Security Response Committee, which works with the contacts in
[SECURITY_CONTACTS](SECURITY_CONTACTS). _Please do not create a public GitHub issue._

## Licensing

See the [LICENSE](LICENSE) file for our project's licensing. We will ask you to confirm the licensing of your contribution.
