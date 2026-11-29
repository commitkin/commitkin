# A producer pull request as GitHub reports it, judged against the repository Commitkin covers.
class PullRequest
  def initialize(payload, repository)
    @payload = payload
    @repository = repository
  end

  def base_sha = @payload.base.sha
  def head_sha = @payload.head.sha

  def fork?
    @payload.head.repo.present? && @payload.head.repo.id != @repository.github_id
  end

  # Only open, ready PRs into the default branch of this repository are compared.
  def eligible?
    @payload.state == "open" && !@payload.draft && @payload.head.repo.present? &&
      @payload.base.ref == @repository.default_branch && @payload.base.repo.id == @repository.github_id
  end

  # GitHub computes mergeability asynchronously; until it says false, a merge may still appear.
  def mergeability_pending?
    @payload.mergeable != false
  end

  # The test merge is used only when its parents are exactly the compared base and head.
  def verified_merge_sha(api)
    merge = @payload.merge_commit_sha if @payload.mergeable
    return unless merge

    merge if api.commit(@repository.full_name, merge).parents.map(&:sha) == [ base_sha, head_sha ]
  end
end
