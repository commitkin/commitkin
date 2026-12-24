require "test_helper"
require_relative "../../script/cli_release"

class CLIReleaseTest < ActiveSupport::TestCase
  TAG = "v1.2.3"
  WORKFLOW = CLIRelease::WORKFLOW
  APP = CLIRelease::ORIGIN
  OLD = Digest::SHA256.hexdigest("previous")
  NEW = Digest::SHA256.hexdigest("commitkin-linux-amd64")

  setup do
    @root = Dir.mktmpdir
    @path = ENV["PATH"]
    @tmpdir = ENV["TMPDIR"]
    ENV["TMPDIR"] = @root
    @original = Dir.pwd
    Dir.chdir(@root)
    FileUtils.mkdir_p(%w[repo/bin repo/runner/assets repo/.github/workflows repo/.kamal/hooks downloads])
    Dir.chdir("repo")
    File.write("runner/VERSION", "1.2.3\n")
    File.write("runner/assets/workflow.yml", "COMMITKIN_ORIGIN BINARY_DIGEST\n")
    @workflow = "      CUSTOM_SETUP: run tests\n      COMMITKIN_BINARY_SHA256: #{OLD}\n"
    File.write(WORKFLOW, @workflow)
    FileUtils.cp_r(Rails.root.join("test/deployment/cli_release/."), ".")
    ENV["PATH"] = "#{Dir.pwd}/bin:#{@path}"

    git("init", "-q", "-b", "master")
    git("config", "user.email", "maintainer@example.org")
    git("config", "user.name", "Example")
    git("config", "commit.gpgsign", "false")
    git("add", ".")
    git("commit", "-qm", "Previous version")
    File.write("../live", git("rev-parse", "HEAD"))
    git("commit", "--allow-empty", "-qm", "Release")
    @revision = git("rev-parse", "HEAD")
    git("tag", "-a", TAG, "-m", TAG)
    git("clone", "-q", "--bare", ".", "../origin")
    git("remote", "add", "origin", "../origin")
    prepare_release
    prepare_downloads
  end

  teardown do
    ENV["PATH"] = @path
    ENV["TMPDIR"] = @tmpdir
    Dir.chdir(@original)
    FileUtils.remove_entry(@root)
  end

  test "deploys and pushes only the verified checksum, then rechecks without repeating either operation" do
    release
    assert_equal @revision, File.read("../live").strip
    assert_equal @workflow.sub(OLD, NEW), File.read(WORKFLOW)
    assert_equal WORKFLOW, git("diff", "--name-only", TAG)
    updated = git("rev-parse", "HEAD")
    assert_equal updated, git("ls-remote", "origin", "refs/heads/master").split.first

    release
    assert_equal updated, git("rev-parse", "HEAD")
    assert_equal [ "deploy" ], File.readlines("../deploys", chomp: true)
    assert_requested :get, "#{APP}/runner/workflow", times: 2
  end

  test "retries a rejected push with the same commit after checking production again" do
    hook = "../origin/hooks/pre-receive"
    File.write(hook, "#!/bin/sh\nexit 1\n")
    File.chmod(0o755, hook)
    assert_raises(CLIRelease::Error) { release }
    pin = git("rev-parse", "HEAD")
    assert_not_equal @revision, pin
    assert_equal @revision, git("ls-remote", "origin", "refs/heads/master").split.first

    File.delete(hook)
    release
    assert_equal pin, git("ls-remote", "origin", "refs/heads/master").split.first
    assert_equal [ "deploy" ], File.readlines("../deploys", chomp: true)
    assert_requested :get, "#{APP}/runner/workflow", times: 2
  end

  test "never pushes an unrelated local commit" do
    git("commit", "--allow-empty", "-qm", "Another change")
    assert_raises(CLIRelease::Error) { release }
    assert_equal @revision, git("ls-remote", "origin", "refs/heads/master").split.first
    assert_not File.exist?("../deploys")
  end

  test "rejects a different version or a dirty checkout" do
    assert_raises(CLIRelease::Error) { CLIRelease.new("v1.2.4").run }
    File.write("other", "uncommitted")
    assert_raises(CLIRelease::Error) { release }
    assert_not File.exist?("../deploys")
  end

  test "refuses to deploy an older release from a newer master" do
    git("commit", "--allow-empty", "-qm", "Another change")
    git("push", "origin", "master")
    assert_raises(CLIRelease::Error) { release }
    assert_not File.exist?("../deploys")
  end

  test "rejects a moved tag before deployment" do
    git("tag", "-f", "-a", TAG, "HEAD^", "-m", "Changed tag")
    assert_raises(CLIRelease::Error) { release }
    assert_not File.exist?("../deploys")
  end

  test "does not deploy when a required push check fails" do
    @checks.last["conclusion"] = "failure"
    File.write("../checks", @checks.to_json)
    assert_raises(CLIRelease::Error) { release }
    assert_not File.exist?("../deploys")
  end

  test "refuses missing assets and a corrupt binary before deployment" do
    File.write("../downloads/commitkin-linux-amd64", "corrupt")
    assert_raises(CLIRelease::Error) { release }
    File.delete("../downloads/commitkin-linux-amd64")
    publish_metadata
    assert_raises(CLIRelease::Error) { release }
    assert_not File.exist?("../deploys")
  end

  test "rejects an inconsistent checksum file even when the download matches its metadata" do
    File.write("../downloads/checksums.txt", "invalid")
    publish_metadata
    assert_raises(CLIRelease::Error) { release }
    assert_not File.exist?("../deploys")
  end

  test "failed deployment leaves the original workflow untouched" do
    FileUtils.touch("../fail")
    assert_raises(CLIRelease::Error) { release }
    assert_equal @workflow, File.read(WORKFLOW)
    assert_equal @revision, git("rev-parse", "HEAD")
  end

  test "a mismatched production binary blocks the pin and can be retried without another deploy" do
    stub_request(:get, "#{APP}/runner/releases/#{NEW}/commitkin-linux-amd64").to_return(body: "wrong")
    assert_raises(CLIRelease::Error) { release }
    assert_equal @workflow, File.read(WORKFLOW)
    prepare_downloads
    release
    assert_equal [ "deploy" ], File.readlines("../deploys", chomp: true)
  end

  test "a missing previous runner blocks the pin" do
    stub_request(:get, "#{APP}/runner/releases/#{OLD}/commitkin-linux-amd64").to_return(status: 404)
    assert_raises(CLIRelease::Error) { release }
    assert_equal @workflow, File.read(WORKFLOW)
  end

  test "an outdated generated workflow blocks the pin" do
    stub_request(:get, "#{APP}/runner/workflow").to_return(body: "#{APP} #{OLD}\n")
    assert_raises(CLIRelease::Error) { release }
    assert_equal @workflow, File.read(WORKFLOW)
  end

  private

  def git(*args)
    output, error, status = Open3.capture3("git", *args)
    raise error unless status.success?
    output.strip
  end

  def release
    capture_io { CLIRelease.new(TAG).run }
  end

  def prepare_release
    @checks = [ [ "CI", "master" ], [ "CLI release", "master" ], [ "CLI release", TAG ] ].map do |name, branch|
      { "workflowName" => name, "headBranch" => branch, "conclusion" => "success", "url" => "https://example.org/check" }
    end
    File.write("../checks", @checks.to_json)
    checksums = CLIRelease::BINARIES.map do |name|
      File.write("../downloads/#{name}", name)
      "#{Digest::SHA256.hexdigest(name)}  #{name}\n"
    end
    File.write("../downloads/checksums.txt", checksums.join)
    publish_metadata
  end

  def publish_metadata
    assets = Dir.glob("../downloads/*").map do |path|
      { name: File.basename(path), size: File.size(path), digest: "sha256:#{Digest::SHA256.file(path).hexdigest}" }
    end
    File.write("../release", { tagName: TAG, isDraft: false, isPrerelease: false, assets: }.to_json)
  end

  def prepare_downloads
    links = CLIRelease::BINARIES.map do |name|
      path = "/runner/releases/#{Digest::SHA256.hexdigest(name)}/#{name}"
      stub_request(:get, APP + path).to_return(body: name)
      %(<a href="#{path}" download="commitkin">Download</a>)
    end
    stub_request(:get, "#{APP}/runner/releases/#{OLD}/commitkin-linux-amd64").to_return(body: "previous")
    stub_request(:get, "#{APP}/cli").to_return(body: links.join)
    stub_request(:get, "#{APP}/runner/workflow").to_return(body: "#{APP} #{NEW}\n")
  end
end
