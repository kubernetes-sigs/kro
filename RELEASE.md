# Release Process

## Overview

A kro release publishes the controller image, the Helm chart, and the static install manifests attached to the GitHub Release. Versioned documentation is cut alongside each release.

The CustomResourceDefinitions in `helm/crds/` ship inside both the chart and the static manifests, and are also a release artifact in their own right. `make manifests` regenerates them from `api/` and copies them into `website/docs/api/crds/` for the API reference; CI fails if either copy is out of date. Helm installs CRDs from a chart's `crds/` directory but never upgrades them, so a release that changes a CRD needs an upgrade guide entry telling users to apply the new CRDs before upgrading the controller.

Releases are partially automated. Pushing a `v*.*.*` tag builds the image and chart into the staging registry and publishes the GitHub Release. Promoting the image and chart to `registry.k8s.io` is a manual pull request against `kubernetes/k8s.io`.

Each release follows these steps:

1. In `kubernetes-sigs/kro`, open a pull request that sets the version strings and cuts the versioned docs. Build the docs site locally to check it, then merge.
2. Push an annotated tag to `kubernetes-sigs/kro`.
3. When the staging build finishes, open a pull request against `kubernetes/k8s.io` that adds the new image and chart digests to `registry.k8s.io/images/k8s-staging-kro/images.yaml`.
4. After that pull request merges, verify the published artifacts.
5. Bump the CLI module in `cmd/kro` to the new tag.

## Versioning and Support

kro follows [semantic versioning](https://semver.org/) and is pre-1.0. Minor releases may contain breaking changes, which are called out in the release notes and in the [upgrade guides](website/docs/docs/upgrading/).

Before 1.0:

- Only the latest minor release is supported. Users are expected to move forward through minor releases rather than stay on an older one.
- Patch releases are cut from `main`.
- Fixes are not routinely backported to earlier minor releases. A security fix may be backported to the previous minor release at the maintainers' discretion; see [Backporting a Security Fix](#backporting-a-security-fix).

Support windows and a regular release cadence for minor versions will be defined for 1.0.

Because patch releases come from `main`, anything merged to `main` ships in the next patch. Maintainers should hold feature merges while a patch release is being prepared, or backport instead if that is not practical.

## Who Can Release

Pushing a release tag requires write access to `kubernetes-sigs/kro`, which comes from the [`kro-admins` team](https://github.com/kubernetes/org/blob/main/config/kubernetes-sigs/sig-cloud-provider/teams.yaml). The team is managed by pull request to `kubernetes/org`, not in the GitHub UI.

Being an approver in [`OWNERS_ALIASES`](OWNERS_ALIASES) is not sufficient. `OWNERS_ALIASES` governs review approval through Prow (`/approve`, `/lgtm`) and grants no repository permission, so it is possible to be a kro approver who cannot push a release tag.

The image promotion pull request in step 3 is approved through [`registry.k8s.io/images/k8s-staging-kro/OWNERS`](https://github.com/kubernetes/k8s.io/blob/main/registry.k8s.io/images/k8s-staging-kro/OWNERS) in `kubernetes/k8s.io`, whose approvers are the kro maintainers. A maintainer other than the one who opened it gives `/lgtm` and `/approve`. Changes to that file are a pull request to `kubernetes/k8s.io`.

## How the Pieces Fit

Several parts of the release live outside this repository:

| Piece | Where it lives | What it does |
| --- | --- | --- |
| `github-release.yaml` | `.github/workflows/` in this repository | On a tag push, renders the static install manifests and creates the GitHub Release with generated notes. Tags containing `-` are marked as prereleases and do not replace the latest release. |
| `kro-push-images` | [`kubernetes/test-infra`](https://github.com/kubernetes/test-infra/blob/master/config/jobs/image-pushing/k8s-staging-kro.yaml) | Prow postsubmit that runs `dev/ci/builds/push-images/` on the trusted build cluster and pushes the image and chart to the staging registry, `us-central1-docker.pkg.dev/k8s-staging-images/kro`. |
| `dev/ci/builds/push-images/` and `dev/tasks/push-images` | this repository | The Cloud Build config and script that the Prow job runs. When `HEAD` is exactly a tag, it builds with that tag as the version. |
| Image promotion | [`kubernetes/k8s.io`](https://github.com/kubernetes/k8s.io/blob/main/registry.k8s.io/images/k8s-staging-kro/images.yaml) | Maps staging digests to production tags. Merging a change makes the promoter copy the artifacts to `registry.k8s.io/kro`. |

Nothing in the release is run by hand with `make release`. The Prow job is the only thing with credentials to push to staging.

## Releasing a New Version

The commands below use `v0.9.4` as the example. Substitute the version being released. See [Release Candidates](#release-candidates) for how a release candidate differs.

### 1. Set Version Strings and Cut the Docs

Open one pull request with two commits, in this order. The tag in step 2 must point at a commit that contains both.

1. **Set the version strings.** Update `KRO_VERSION` in `website/docs/docs/getting-started/01-Installation.md` and `RELEASE_VERSION` in `website/docs/docs/advanced/03-controller-tuning.md`. `KRO_VERSION` is bare (`0.9.4`); `RELEASE_VERSION` keeps the `v` (`v0.9.4`). Commit as `set KRO version to 0.9.4`.

2. **Cut the versioned docs.** From `website/`:

   ```bash
   npm run docusaurus docs:version 0.9.4   # no "v" prefix
   ```

   This copies `website/docs/` into `website/versioned_docs/version-0.9.4/`, adds a versioned sidebar, and adds the version to the start of `website/versions.json`. Then set `lastVersion` in `website/docusaurus.config.ts` to `0.9.4`; it controls which version is served at the unversioned URLs and shown as latest. Commit as `cut docs v0.9.4`.

Setting the strings first means the snapshot inherits them. Cutting the snapshot first means making the same edit twice, once in `website/docs/` and once in the snapshot.

The snapshot is a large generated diff: v0.9.4 was 69 files. Review the handful of files that are not snapshot content. `helm/Chart.yaml` and `helm/values.yaml` are not edited; `make inject-helm-version` stamps the version at build time.

Before merging:

- Land any documentation still in flight for this release. The snapshot freezes the docs as of the merge.
- From `website/`, run `npm run typecheck`, `npm test`, and `npm run build`. The site sets `onBrokenLinks: "throw"`, so a broken link fails the build.
- Check that the new version has its own routes, that its internal links stay within that version, and that the homepage and latest-version banner link to the intended stable docs.
- If this release reorganizes the docs, add redirects for moved pages with `@docusaurus/plugin-client-redirects`, in the same pull request that moves `lastVersion`. They cannot be added earlier, because the old paths are still live routes served by the previous version.

The docs deployment workflow publishes every version when the pull request merges. A tag is not needed to publish docs.

Example: [kubernetes-sigs/kro#1394](https://github.com/kubernetes-sigs/kro/pull/1394).

### 2. Push the Tag

Pushing the tag starts both the GitHub Release workflow and the Prow build. It cannot be undone cleanly.

The tag must be annotated with a message equal to the tag name, must point at the merged commit from step 1, and must be pushed to `kubernetes-sigs/kro` rather than a fork. Pin it to an explicit SHA so a pull request merging in the meantime cannot slip into the release.

```bash
git fetch upstream
git tag -a v0.9.4 <sha> -m "v0.9.4"
git show v0.9.4 --stat | head -5   # confirm it points at the docs cut
git push upstream v0.9.4
```

Tide merges pull requests only after labels and checks allow, and often retests first. A pull request with `approved` and `lgtm` may not have merged yet; confirm `main` has moved before tagging.

### 3. Promote the Image and Chart

The GitHub Release appears within a few minutes: [github-release.yaml runs](https://github.com/kubernetes-sigs/kro/actions/workflows/github-release.yaml). The staging build takes longer: [Prow](https://prow.k8s.io/?repo=kubernetes-sigs%2Fkro&job=kro-push-images) and [TestGrid](https://testgrid.k8s.io/sig-cloud-provider-kro-postsubmits).

The GitHub Release is published before the artifacts exist on `registry.k8s.io`. Until promotion completes, the install instructions point at images and charts that cannot be pulled. This is expected; keep promotion prompt.

When the staging build succeeds, get the two digests with [`crane`](https://github.com/google/go-containerregistry):

```bash
crane digest us-central1-docker.pkg.dev/k8s-staging-images/kro/kro:v0.9.4
crane digest us-central1-docker.pkg.dev/k8s-staging-images/kro/charts/kro:v0.9.4
```

Both staging tags keep the `v`, because they follow the git tag.

Open a pull request against `kubernetes/k8s.io` that edits `registry.k8s.io/images/k8s-staging-kro/images.yaml`, adding one line to each section after the previous release. **The image tag keeps the `v`; the chart tag drops it**, because Helm chart versions must be bare semver.

```yaml
- name: kro
  dmap:
    "sha256:<image digest>": ["v0.9.4"]
- name: charts/kro
  dmap:
    "sha256:<chart digest>": ["0.9.4"]
```

Title it `chore(kro): promote kro v0.9.4 image and helm chart` and include `/sig cloud-provider` in the description. Ask another kro maintainer for `/lgtm` and `/approve`; see [Who Can Release](#who-can-release).

Example: [kubernetes/k8s.io#9903](https://github.com/kubernetes/k8s.io/pull/9903).

### 4. Verify

After the promotion pull request merges and the promoter has run:

```bash
crane digest registry.k8s.io/kro/kro:v0.9.4
helm pull oci://registry.k8s.io/kro/charts/kro --version 0.9.4
```

Confirm that:

- the production image digest matches the promoted digest
- the image referenced in `kro-core-install-manifests.yaml` on the GitHub Release can be pulled, since it is the first thing a user runs
- the CRDs in the chart and the static manifests match `helm/crds/` at the tag, and any CRD change since the previous release is covered in the [upgrade guide](website/docs/docs/upgrading/) for this version
- the generated release notes read correctly; edit the release description to add highlights or a security note where needed

### 5. Bump the CLI

`cmd/kro` is a separate Go module that requires `github.com/kubernetes-sigs/kro` at a released version. Until it is bumped, `kro validate` and `kro generate` compile RGDs with the previous release's code. After the tag is pushed, open a pull request that moves it to the new tag:

```bash
cd cmd/kro
go get github.com/kubernetes-sigs/kro@v0.9.4
go mod tidy
go build ./... && go test ./...
```

## Release Candidates

A release candidate such as `v0.10.0-rc.0` follows the same steps, with these differences in step 1. Example: [kubernetes-sigs/kro#1443](https://github.com/kubernetes-sigs/kro/pull/1443).

- The docs pull request needs one commit, not two. Cut the snapshot with the full version: `npm run docusaurus docs:version 0.10.0-rc.0`.
- Set the version strings **in the new snapshot only**. `website/docs/` keeps pointing at the latest stable release, so the development docs do not tell users to install a release candidate.
- Pin install and upgrade commands in the snapshot to the release candidate. An unpinned Helm command or GitHub's `releases/latest` endpoint selects the latest stable release instead.
- Leave `lastVersion` at the latest stable release. The release candidate is still served under its own path, appears in the version dropdown, and shows an unreleased banner linking to the stable docs.

No change to the tag or the workflow is needed: tags containing `-` are published as prereleases automatically.

A release candidate is not installable from `registry.k8s.io` until step 3 completes. Do not announce it for testing before then.

## Backporting a Security Fix

Backports are the exception, not the norm. When the maintainers decide a security fix should also ship for the previous minor release:

1. Create a `release-v0.<minor>.x` branch in `kubernetes-sigs/kro` from the latest tag of that minor, if it does not already exist.
2. Cherry-pick the fix onto a branch in your fork and open a pull request into the release branch.
3. After it merges, tag the head of the release branch and continue from [step 2](#2-push-the-tag).

The previous minor's versioned docs already exist, so the docs cut in step 1 is only a version string update in that version's snapshot.

This path has not yet been exercised. Confirm that the Prow build and the release workflow both run for a tag on a release branch before relying on it.
