require "test_helper"

class ConsumerTest < ActiveSupport::TestCase
  test "Go verification accepts package and test selection and rejects driver overrides" do
    library = build(:library, ecosystem: "go", name: "example.org/prices/v2", manifest_path: "go.mod")
    consumer = build(:consumer, library:, command: "go test ./... -tags smoke -race -short -timeout=20s -run '^TestCost$'")
    assert_predicate consumer, :valid?
    %w[-exec=sh -count=0 -list=. -mod=vendor ../other].each do |arg|
      consumer.command = "go test #{arg}"
      assert_not consumer.valid?
      assert_includes consumer.errors[:command], I18n.t("errors.messages.invalid")
    end
  end

  test "PHP verification accepts PHPUnit selection and rejects scripts and report overrides" do
    library = build(:library, ecosystem: "php", name: "acme/prices", manifest_path: "composer.json")
    consumer = build(:consumer, library:)
    [ "vendor/bin/phpunit", "php ./vendor/bin/phpunit --filter=total --testsuite unit -c phpunit.xml tests/PricesTest.php" ].each do |command|
      consumer.command = command
      assert_predicate consumer, :valid?
    end
    [ "composer test", "vendor/bin/pest", "vendor/bin/phpunit --log-junit stale.xml", "vendor/bin/phpunit --filter", "vendor/bin/phpunit ../other" ].each do |command|
      consumer.command = command
      assert_not consumer.valid?, command
    end
  end

  test "Rust verification accepts cargo test selection and rejects other Cargo options" do
    consumer = build(:consumer, library: build(:library, ecosystem: "rust"))
    [ "cargo test", "cargo test --lib --features=json total -- --exact" ].each do |command|
      consumer.command = command
      assert consumer.valid?, command
    end
    [ "cargo test --release", "cargo test -- --nocapture", "cargo test one two", "cargo bench" ].each do |command|
      consumer.command = command
      assert_not consumer.valid?, command
      assert consumer.errors.added?(:command, :invalid)
    end
  end

  test "npm verification accepts package scripts and node --test only with the node framework" do
    consumer = build(:consumer, library: build(:library, ecosystem: "npm"), framework: "jest")
    [ "npm test", "npm run test:unit" ].each do |command|
      consumer.command = command
      assert consumer.valid?, command
    end
    [ "node --test", "npx jest", "npm run ../test" ].each do |command|
      consumer.command = command
      assert_not consumer.valid?, command
      assert consumer.errors.added?(:command, :invalid)
    end

    consumer.assign_attributes(framework: "node", command: "node --test")
    assert_predicate consumer, :valid?
  end

  test "Python verification runs pytest directly only with the pytest framework" do
    consumer = build(:consumer, library: build(:library, ecosystem: "python"), framework: "pytest")
    [ "pytest tests", "python -m pytest" ].each do |command|
      consumer.command = command
      assert consumer.valid?, command
    end

    consumer.framework = "unittest"
    consumer.command = "python -m unittest discover"
    assert_predicate consumer, :valid?
    [ "pytest", "python -m pytest", "tox" ].each do |command|
      consumer.command = command
      assert_not consumer.valid?, command
      assert consumer.errors.added?(:command, :invalid)
    end
  end

  setup do
    @producer = repositories(:one)
    @library = create(:library, repository: @producer)
  end

  test "an internal consumer is authorized only within its library's installation" do
    internal = create(:consumer, library: @library)

    assert internal.authorized?
    assert_includes Consumer.authorized, internal
  end

  test "an enrolled consumer is authorized only while its enrollment is active" do
    enrollment = create(:enrollment, producer: @producer, app: create(:repository))
    consumer = create(:consumer, library: @library, repository: enrollment.app, enrollment:)
    assert consumer.authorized?
    assert_includes Consumer.authorized, consumer

    enrollment.app.update!(archived: true)
    assert_not consumer.reload.authorized?
    assert_not_includes Consumer.authorized, consumer
  end

  test "a test command must start with a supported runner and cannot be a dry run" do
    consumer = build(:consumer, library: @library)

    [ "bundle exec rspec spec/billing", "bin/rails test test/models", "bundle exec rake test", "bundle exec rails test" ].each do |command|
      consumer.command = command
      assert consumer.valid?, command
    end
    [ "rspec", "bundle exec rspec --dry-run", "bundle exec rspec 'unbalanced", "make test" ].each do |command|
      consumer.command = command
      assert_not consumer.valid?, command
      assert consumer.errors.added?(:command, :invalid)
    end
  end

  test "explicit consumer configuration takes precedence over matched setup recipe defaults" do
    app = create(:repository, github_installation: @producer.github_installation)
    recipe = create(:setup_recipe, ecosystem: "ruby", consumer_repo: app.full_name, test_cmd: "bundle exec rspec",
      upstream_packages: [ @library.name ])
    consumer = create(:consumer, library: @library, repository: app, command: nil)

    assert_equal recipe, consumer.matched_setup_recipe
    assert_equal "bundle exec rspec", consumer.effective_command
    assert consumer.accepts_recipe_command?(recipe)

    consumer.update!(command: "bundle exec rspec spec/custom", state: "enabled", configuration_key: SecureRandom.uuid)
    assert_equal "bundle exec rspec spec/custom", consumer.effective_command
  end

  test "python consumers infer framework from recipe test commands unless explicitly configured" do
    python_repo = create(:repository, github_installation: @producer.github_installation)
    python_lib = create(:library, repository: python_repo, ecosystem: "python", name: "gridformat", manifest_path: "pyproject.toml")
    app = create(:repository, github_installation: @producer.github_installation)
    recipe = create(:setup_recipe, ecosystem: "python", consumer_repo: app.full_name, test_cmd: "pytest -q",
      upstream_packages: [ python_lib.name ])
    consumer = create(:consumer, library: python_lib, repository: app, lockfile: "uv.lock")

    assert_equal "pytest", consumer.effective_framework(setup_recipe: recipe)
    assert consumer.accepts_recipe_command?(recipe)

    consumer.update!(framework: "unittest", command: "python -m unittest discover", state: "enabled", configuration_key: SecureRandom.uuid)
    assert_equal "unittest", consumer.effective_framework(setup_recipe: recipe)
    assert_equal "python -m unittest discover", consumer.effective_command(setup_recipe: recipe)
  end

  test "native_ci_workdir returns the lockfile directory only when nested" do
    assert_nil build(:consumer, library: @library, lockfile: "Gemfile.lock").native_ci_workdir
    assert_equal "engines/admin", build(:consumer, library: @library, lockfile: "engines/admin/Gemfile.lock").native_ci_workdir
  end
end
