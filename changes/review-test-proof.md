### Added

- Reviewing agents can run one narrow test with `run_build` in their own isolated review copy and build copy (without commit, push, artifacts, or browser rights), and attach an optional `proof` (`{test, output}`) to `review_task` findings shown in fenced data blocks without changing the repository. Non-review builds take priority at the builder, reviews fall back to reading when no builder is available, and reviews of outside issues or pull requests keep the same confinement and narrowed network, variable, and internet limits as other outside jobs.
