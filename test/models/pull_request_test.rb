require "test_helper"

class PullRequestTest < ActiveSupport::TestCase
  setup { @repository = repositories(:one) }

  test "an open, ready PR into the default branch of this repository is eligible" do
    assert pull_request.eligible?
    assert_not pull_request(state: "closed").eligible?
    assert_not pull_request(draft: true).eligible?
    assert_not pull_request(base: { ref: "release", sha: "a", repo: { id: @repository.github_id } }).eligible?
    assert_not pull_request(head: { sha: "b", repo: nil }).eligible?
  end

  test "a head from another repository is a fork" do
    assert_not pull_request.fork?
    assert pull_request(head: { sha: "b", repo: { id: 999 } }).fork?
  end

  test "mergeability stays pending until GitHub says the PR cannot merge" do
    assert pull_request(mergeable: nil).mergeability_pending?
    assert pull_request(mergeable: true).mergeability_pending?
    assert_not pull_request(mergeable: false).mergeability_pending?
  end

  test "the test merge is used only when its parents are the compared base and head" do
    api = Minitest::Mock.new
    api.expect(:commit, Sawyer::Resource.new(Sawyer::Agent.new("https://api.github.com"), parents: [ { sha: "a" }, { sha: "b" } ]), [ @repository.full_name, "m" ])
    assert_equal "m", pull_request.verified_merge_sha(api)

    api.expect(:commit, Sawyer::Resource.new(Sawyer::Agent.new("https://api.github.com"), parents: [ { sha: "old" }, { sha: "b" } ]), [ @repository.full_name, "m" ])
    assert_nil pull_request.verified_merge_sha(api)
    assert_nil pull_request(mergeable: false).verified_merge_sha(api)
    api.verify
  end

  private

  def pull_request(**overrides)
    payload = { state: "open", draft: false, mergeable: true, merge_commit_sha: "m",
      base: { ref: "main", sha: "a", repo: { id: @repository.github_id } },
      head: { sha: "b", repo: { id: @repository.github_id } } }.merge(overrides)
    PullRequest.new(Sawyer::Resource.new(Sawyer::Agent.new("https://api.github.com"), payload), @repository)
  end
end
