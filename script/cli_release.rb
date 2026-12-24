require "digest"
require "json"
require "net/http"
require "open3"
require "tmpdir"
require "nokogiri"

class CLIRelease
  class Error < StandardError; end

  REPOSITORY = "commitkin/commitkin"
  ORIGIN = "https://app.commitkin.com"
  BINARIES = %w[commitkin-linux-amd64 commitkin-linux-arm64 commitkin-darwin-amd64 commitkin-darwin-arm64]
  WORKFLOW = ".github/workflows/commitkin-compatibility.yml"
  PIN = /^      COMMITKIN_BINARY_SHA256: ([a-f0-9]{64})$/

  def initialize(tag)
    @tag = tag
  end

  def run
    raise Error, "Expected a stable vX.Y.Z tag" unless /\Av(?:0|[1-9]\d*)(?:\.(?:0|[1-9]\d*)){2}\z/.match?(@tag)
    raise Error, "Version does not match runner/VERSION" unless @tag == "v#{File.read("runner/VERSION").strip}"

    @revision = git("rev-parse", "refs/tags/#{@tag}^{commit}")
    @head = git("rev-parse", "HEAD")
    remote = check_checkout!
    verify_checks!
    puts "Verified #{@tag}, master and release checks"
    digests = release_digests
    original = command("git", "show", "#{@revision}:#{WORKFLOW}")
    previous = original.scan(PIN).flatten
    raise Error, "Expected one runner checksum in #{WORKFLOW}" unless previous.one?

    digest = digests.fetch("commitkin-linux-amd64")
    updated = original.sub(PIN, "      COMMITKIN_BINARY_SHA256: #{digest}")
    if remote != @head
      verify_pin_commit!(updated)
    elsif @head != @revision && File.read(WORKFLOW).scan(PIN).flatten != [ digest ]
      raise Error, "Use the tagged master revision to change the workflow pin"
    end

    ensure_deployed!
    verify_production!(digests, previous.first)
    raise Error, "Remote master changed" unless check_checkout! == remote
    if remote == @revision && updated != original
      publish_pin!(updated)
    else
      puts "Workflow already pinned"
    end
    wait_for_ci!(@head) if @head != @revision
    puts "Verified #{@tag} (#{@revision}) on #{ORIGIN}"
  end

  private

  def ensure_deployed!
    live = live_revision
    if live == @revision || live == @head
      puts "Already deployed #{live}"
      command(".kamal/hooks/post-deploy")
    else
      raise Error, "Refusing to deploy an older tag over a newer checkout" unless @head == @revision
      git("merge-base", "--is-ancestor", live, @revision)
      check_checkout!
      deploy!
      raise Error, "Production is not running #{@revision}" unless live_revision == @revision
    end
  end

  def command(*args)
    output, _, status = Open3.capture3(*args)
    raise Error, "Command failed: #{args.first(3).join(" ")} (exit #{status.exitstatus})" unless status.success?
    output
  end

  def git(*args)
    command("git", *args).chomp
  end

  def check_checkout!
    unless git("branch", "--show-current") == "master" && git("rev-parse", "HEAD") == @head && git("status", "--porcelain").empty?
      raise Error, "Expected a clean, unchanged master checkout"
    end
    git("merge-base", "--is-ancestor", @revision, @head)
    refs = git("ls-remote", "origin", "refs/heads/master", "refs/tags/#{@tag}", "refs/tags/#{@tag}^{}")
      .lines.to_h { |line| line.split.reverse }
    remote = refs.fetch("refs/heads/master")
    unless [ @head, @revision ].include?(remote) && refs["refs/tags/#{@tag}"] == git("rev-parse", "refs/tags/#{@tag}") &&
        refs["refs/tags/#{@tag}^{}"] == @revision
      raise Error, "Remote master or annotated tag does not match the checkout"
    end
    remote
  end

  def runs(sha)
    JSON.parse(command("gh", "run", "list", "--repo", REPOSITORY, "--event", "push", "--commit", sha,
      "--json", "workflowName,headBranch,conclusion,url"))
  end

  def verify_checks!
    checks = runs(@revision)
    [ [ "CI", "master" ], [ "CLI release", "master" ], [ "CLI release", @tag ] ].each do |name, branch|
      run = checks.find { it.fetch("workflowName") == name && it.fetch("headBranch") == branch }
      raise Error, "#{name} has not passed on #{branch} at #{@revision}" unless run && run.fetch("conclusion") == "success"
    end
  end

  def release_digests
    release = JSON.parse(command("gh", "release", "view", "--repo", REPOSITORY, "--json", "tagName,isDraft,isPrerelease,assets"))
    unless release.fetch("tagName") == @tag && !release.fetch("isDraft") && !release.fetch("isPrerelease")
      raise Error, "#{@tag} is not the latest stable release"
    end
    assets = release.fetch("assets")
    unless assets.map { it.fetch("name") }.sort == (BINARIES + [ "checksums.txt" ]).sort
      raise Error, "Expected four binaries and checksums.txt"
    end

    Dir.mktmpdir do |dir|
      command("gh", "release", "download", @tag, "--repo", REPOSITORY, "--dir", dir)
      digests = assets.to_h do |asset|
        name = asset.fetch("name")
        path = File.join(dir, name)
        digest = Digest::SHA256.file(path).hexdigest
        unless asset.fetch("size") == File.size(path) && asset.fetch("digest") == "sha256:#{digest}"
          raise Error, "GitHub asset mismatch for #{name}"
        end
        [ name, digest ]
      end
      digests.delete("checksums.txt")
      checksums = File.readlines(File.join(dir, "checksums.txt"), chomp: true)
      raise Error, "Invalid release checksums" unless checksums.sort == digests.map { |name, sha| "#{sha}  #{name}" }.sort
      digests
    end
  end

  def live_revision
    revision = command("bin/kamal", "app", "version", "--quiet").strip
    raise Error, "Expected one production revision" unless /\A[0-9a-f]{40}\z/.match?(revision)
    revision
  end

  def deploy!
    log = command("mktemp").chomp
    puts "Deploying #{@revision}. Private log at #{log}"
    unless system("(umask 022 && mise exec -- bin/kamal deploy)", out: log, err: [ :child, :out ])
      raise Error, "Deployment failed. Check #{log}"
    end
  end

  def fetch(path)
    response = Net::HTTP.get_response(URI("#{ORIGIN}#{path}"))
    raise Error, "#{path} returned HTTP #{response.code}" unless response.is_a?(Net::HTTPOK)
    response.body
  end

  def verify_production!(digests, previous)
    links = Nokogiri::HTML(fetch("/cli")).css("a[download]").map { it["href"] }
    digests.each do |name, sha|
      path = "/runner/releases/#{sha}/#{name}"
      raise Error, "Missing download link for #{name}" unless links.include?(path)
      verify_download!(name, sha)
    end
    linux = digests.fetch("commitkin-linux-amd64")
    verify_download!("commitkin-linux-amd64", previous) unless previous == linux
    template = File.read("runner/assets/workflow.yml").gsub("COMMITKIN_ORIGIN", ORIGIN).gsub("BINARY_DIGEST", linux)
    raise Error, "Generated workflow mismatch" unless fetch("/runner/workflow") == template
  end

  def verify_download!(name, sha)
    bytes = fetch("/runner/releases/#{sha}/#{name}")
    raise Error, "Production checksum mismatch for #{name}" unless Digest::SHA256.hexdigest(bytes) == sha
    puts "Verified #{name} #{sha}"
  end

  def pin_message
    "Pin downstream checks to Commitkin CLI #{@tag}"
  end

  def verify_pin_commit!(updated)
    unless git("show", "-s", "--format=%P", @head) == @revision && git("log", "-1", "--format=%B", @head).chomp == pin_message &&
        git("diff", "--name-only", @revision, @head) == WORKFLOW && command("git", "show", "#{@head}:#{WORKFLOW}") == updated
      raise Error, "Expected only the generated checksum commit. Inspect the checkout before pushing"
    end
  end

  def publish_pin!(updated)
    if @head == @revision
      File.write(WORKFLOW, updated)
      git("diff", "--check", "--", WORKFLOW)
      git("commit", "--only", "-m", pin_message, "--", WORKFLOW)
      @head = git("rev-parse", "HEAD")
    end
    verify_pin_commit!(updated)
    git("push", "origin", "#{@head}:refs/heads/master")
    raise Error, "Failed to confirm remote pin" unless check_checkout! == @head
    puts "Pushed #{@head}"
  end

  def wait_for_ci!(commit)
    90.times do
      run = runs(commit).find { it.fetch("workflowName") == "CI" && it.fetch("headBranch") == "master" }
      if run && !run.fetch("conclusion").to_s.empty?
        raise Error, "CI failed at #{run.fetch("url")}" unless run.fetch("conclusion") == "success"
        puts "CI passed at #{run.fetch("url")}"
        return
      end
      sleep 10
    end
    raise Error, "Timed out waiting for CI on #{commit}"
  end
end
