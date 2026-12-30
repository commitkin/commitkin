module GitHubHelper
  def github_repository_url(repository, *path)
    [ "https://github.com", repository.full_name, *path ].join("/")
  end

  def github_workflow_run_url(repository, run_id)
    github_repository_url(repository, "actions/runs", run_id)
  end

  def github_workflow_file_url(repository)
    github_repository_url(repository, "blob", repository.default_branch, ".github/workflows", Execution::WORKFLOW)
  end

  def github_pull_request_url(repository, number)
    github_repository_url(repository, "pull", number)
  end

  def github_commit_url(repository, sha)
    github_repository_url(repository, "commit", sha)
  end

  def github_full_name_url(full_name, *path)
    [ "https://github.com", full_name, *path ].join("/")
  end
end
